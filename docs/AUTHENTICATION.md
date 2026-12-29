# Authentication & Authorization

NinerLog API uses JWT-based authentication with optional TOTP two-factor authentication, account lockout protection, and per-IP rate limiting.

## Authentication modes

A deployment runs in exactly one of two modes. Everything else in this document
describes **local** mode, which is the default and what `ninerlog.com` runs.

| Mode | Enabled by | Credentials owned by |
|---|---|---|
| **local** | the default | NinerLog — passwords, optional TOTP, optional passkeys |
| **oidc** | `OIDC_ISSUER` is set | An external OpenID Connect provider, entirely |

Setting `OIDC_ISSUER` is a mode switch, not an additional sign-in method: it
disables password login, registration, email verification, password reset, TOTP
and passkeys, all of which then answer **503**. Leaving any of them reachable
would be a way around the provider's own MFA, lockout and offboarding policy.

Clients discover the mode from the public `GET /api/v1/auth/providers`. Token
architecture, refresh and logout below are identical in both modes — OIDC only
replaces how the first token pair is obtained.

Full setup, provider recipes and migration guidance: **[OIDC.md](./OIDC.md)**.

## Token Architecture

> **[SESSION_CONTRACT.md](./SESSION_CONTRACT.md) is binding on this repo and on
> `ninerlog-frontend`.** It governs concurrent sessions, rotation, the reuse grace window and
> what each failure status means to a client. This section summarises it; the contract wins
> on any disagreement.

| Token | Lifetime | Purpose |
|---|---|---|
| Access token | 15 minutes | Authenticates API requests (`Authorization: Bearer <token>`) |
| Refresh token | 7 days | Obtains new access/refresh token pairs |
| 2FA challenge token | 5 minutes | Short-lived token issued when 2FA is required at login |

All tokens are signed with **HS256**. Access and 2FA tokens use `JWT_SECRET`; refresh tokens use `REFRESH_SECRET`.

**Claims:**

```json
{
  "user_id": "uuid",
  "session_id": "uuid",
  "jti": "unique-token-id",
  "exp": 1234567890,
  "iat": 1234567890
}
```

`session_id` identifies the login the token belongs to and is preserved across rotation, so a
session is a chain of refresh-token rows rather than a single token. It is absent on 2FA
challenge tokens, which additionally carry `"sub": "2fa-challenge"`.

---

## Password policy

Every flow that sets a local password — registration, password change and
password reset — validates it against the same policy
(`validatePassword` in `internal/service/password_policy.go`):

| Rule | Detail |
| --- | --- |
| Length | 12–72 bytes. The upper bound is bcrypt's: it silently truncates beyond 72 bytes, so a longer password would hash to the same digest as its prefix. |
| Lowercase | At least one lowercase letter |
| Uppercase | At least one uppercase (or titlecase) letter |
| Digit | At least one decimal digit |
| Special | At least one rune that is neither a letter nor a number — punctuation, symbols and spaces all qualify |

A length violation returns `ErrPasswordTooShort` / `ErrPasswordTooLong`; a
missing character class returns `ErrPasswordTooWeak`. All three map to `400`.

The policy applies only to passwords being **set**. Existing passwords are never
re-validated at login, so accounts created before this policy keep working until
their owner changes the password.

The frontend mirrors these rules in `src/lib/passwordStrength.ts` to drive its
signup strength meter. The two must stay in step — the client is advisory, the
service is authoritative.

---

## Authentication Flows

### Registration

```
POST /api/v1/auth/register
```

Self-service registration is open by default. `REGISTRATION_ENABLED=false` closes
it: the endpoint answers **403** with `code: registration_disabled` before reading the
body, and `GET /api/v1/auth/providers` reports `registrationEnabled: false` so clients
hide the sign-up form. Existing accounts, login, password reset and every other flow are
unaffected, and the admin console reports the state as `registrationEnabled` under
`GET /admin/config`. In OIDC mode registration is already off and the endpoint keeps
answering 503.

**Request:**
```json
{
  "email": "pilot@example.com",
  "password": "SecurePass123!",
  "name": "Jane Doe"
}
```

**Validation:**
- Email — required, ≤255 characters, valid format
- Password — required, must satisfy the [password policy](#password-policy)
- Name — required
- `acceptedDocuments` — required when the server publishes [legal documents](./LEGAL_DOCUMENTS.md):
  the type and version of each current one

**201 Created:**
```json
{
  "accessToken": "eyJ...",
  "refreshToken": "eyJ...",
  "expiresIn": 900,
  "user": {
    "id": "uuid",
    "email": "pilot@example.com",
    "name": "Jane Doe",
    "twoFactorEnabled": false,
    "isAdmin": false
  }
}
```

**Errors:** `400` validation failure, `403` `legal_acceptance_required` when a current legal
document is not accepted, `409` email already registered.

---

### Unverified account lifecycle

When SMTP is configured, registration creates the account with
`email_verified = false` and it cannot log in until the address is confirmed.
`POST /auth/verify-email` only confirms the address — it returns
`{ "email", "message" }` and starts no session, so a verification link (including
one sent to a new address after an email change) never signs anyone in. The user
then logs in with their password and, if enabled, their second factor.
Without SMTP, registration marks the account verified immediately — there is no
way to ask for confirmation, so nothing below applies.

> **Never runs in OIDC mode.** With an identity provider in charge, local
> registration and email verification are switched off entirely, so
> `email_verified = false` no longer means "an abandoned signup". It means the
> provider did not assert `email_verified` for an account somebody may be using
> daily. Reaping on that signal would delete live accounts, so the service is
> not constructed at all when `OIDC_ISSUER` is set — no worker, no admin
> endpoint, and `UNVERIFIED_CLEANUP_ENABLED=true` cannot override it.

An account that never confirms is a dead account: it holds nothing and cannot be
used. Rather than accumulating forever, it is reminded once and then reaped.

```
signup ──24h──> reminder email ──30d──> account deleted
                (starts the clock)      (irreversible, cascades)
```

1. **Reminder.** A sweep (hourly by default) finds accounts unverified longer
   than `UNVERIFIED_REMINDER_AFTER`, mints a fresh verification token, and sends
   a reminder that states the deletion deadline outright.
2. **Retention.** The reminder timestamp — not the signup date — starts the
   clock. `UNVERIFIED_ACCOUNT_RETENTION` after it, the account is deleted along
   with everything it owns via `ON DELETE CASCADE`.
3. **Confirming at any point** during the window flips `email_verified` and
   removes the account from scope permanently.

**Accounts that are never reaped.** The per-account guards below are enforced in
SQL at both the listing and the deletion so neither can drift from the other.
They are a second line of defence behind the OIDC-mode refusal above: a
deployment that ran OIDC and later switched back to local auth still holds
provider-provisioned accounts, and those must not become reapable just because
the mode changed.

| Excluded | Why |
| --- | --- |
| `email_verified = true` | Nothing to chase |
| `last_login_at IS NOT NULL` | The account is in use, whatever the flag says |
| Linked to an OIDC identity | Authenticates through its provider; our verification link is irrelevant to it |


**Send failures.** The stamp only goes on when the outcome is final:

- **Delivered** → clock starts.
- **Permanently undeliverable** (mailbox does not exist, or the address is
  already suppressed) → clock starts anyway. No later attempt would do better,
  and without the stamp the account would never be reaped at all. The full
  retention window still applies — a hard bounce does not shorten it.
- **Transient failure** (our SMTP server is down, greylisting) → nothing is
  stamped, and the account is retried on the next sweep. An outage must never
  start deletion clocks.

**Configuration** (all optional):

| Variable | Default | Meaning |
| --- | --- | --- |
| `UNVERIFIED_CLEANUP_ENABLED` | `true` | Set to `false` to keep dead rows rather than risk deleting one. Cannot switch the feature **on** — SMTP and non-OIDC mode are both prerequisites |
| `UNVERIFIED_REMINDER_AFTER` | `24h` | Delay from signup to the reminder |
| `UNVERIFIED_ACCOUNT_RETENTION` | `720h` (30d) | Grace period from the reminder to deletion |
| `UNVERIFIED_CLEANUP_INTERVAL` | `1h` | How often the sweep runs |

An unparseable or non-positive value falls back to the default rather than
disabling a step — a typo must not quietly reap accounts on a schedule nobody
chose.

`GET /api/v1/admin/config` reports `unverifiedCleanupEnabled` and, when it is
off, `unverifiedCleanupDisabledReason` (`oidc_mode`, `smtp_not_configured`, or
`disabled_by_configuration`), so a disabled reaper is explained rather than
merely absent.

`POST /api/v1/admin/maintenance/cleanup-unverified` runs a sweep on demand, and
answers `503` on a deployment where the reaper does not run.
`GET /api/v1/admin/users` reports `verificationReminderSentAt`,
`scheduledDeletionAt`, and `emailSuppressed` for accounts still in the window.

### Email deliverability

An SMTP client learns about delivery only during the SMTP conversation, so that
is what is recorded. Every send writes a row to `email_delivery_events` with the
outcome and the server's reply code, and a permanent recipient-level refusal
adds the address to `email_suppressions`, after which nothing is sent to it.
Delivery events are deleted after 24 hours. Deleting an account also deletes its
delivery events and its suppression entry.

The classification depends on **which command** was refused, so the send path
runs the conversation step by step instead of calling `smtp.SendMail`:

| Outcome | Cause | Suppresses the address? |
| --- | --- | --- |
| `delivered` | Message accepted | — |
| `hard_bounce` | 5xx to `RCPT TO` | **Yes** |
| `soft_bounce` | 4xx to `RCPT TO`, or 4xx after the body | No |
| `rejected` | 5xx after the message body — size, content, reputation | No |
| `server_error` | Dial, TLS, `AUTH`, or `MAIL FROM` failure | No |
| `invalid_address` | Failed to parse; never dialled | Yes |
| `suppressed` | Refused before dialling | Yes (already) |
| `dry_run` | SMTP not configured | — |

A 5xx from `AUTH` and a 5xx from `RCPT TO` are both permanent replies. Treating
them alike would mean one stale SMTP password suppressed every address the
system mails, which is why authentication and envelope failures can never be
bounces.

**Not covered:** asynchronous bounces. Most servers accept a message and bounce
it later via a DSN to the `Return-Path` address. Catching those needs a mailbox
polled over IMAP (with VERP addressing) or an ESP with webhooks; neither exists
here, so `delivered` means "the receiving server accepted it", not "it reached
an inbox".

Administrators can inspect the log at `GET /api/v1/admin/email/deliveries`, list
suppressions at `GET /api/v1/admin/email/suppressions`, and lift one with
`DELETE /api/v1/admin/email/suppressions/{email}` when a mailbox is known to
work again.

---

### Login

```
POST /api/v1/auth/login
```

**Request:**
```json
{
  "email": "pilot@example.com",
  "password": "securepilotpass"
}
```

**200 OK** (no 2FA):
```json
{
  "accessToken": "eyJ...",
  "refreshToken": "eyJ...",
  "expiresIn": 900,
  "user": { ... }
}
```

**200 OK** (2FA enabled — see [Two-Factor Authentication](#two-factor-authentication-totp)):
```json
{
  "requiresTwoFactor": true,
  "twoFactorToken": "eyJ..."
}
```

In the OpenAPI spec the 200 is a `oneOf` over `AuthResponse` and
`TwoFactorLoginRequired`. The two are mutually exclusive — `requiresTwoFactor`
appears only on the challenge, and the token fields only on a completed login —
so a generated client can switch on it without probing.

**Errors:** `401` invalid credentials (`code: invalid_credentials`), `403` account disabled, `429` account locked (too many failed attempts).

Login starts a **new session** and leaves the user's other sessions alone — see
[Sessions](#sessions). For an account with 2FA enabled the password step issues no tokens at
all; `POST /auth/2fa/login` starts the session once the second factor passes.

**Last login** (`users.last_login_at`, exposed as `lastLoginAt` in the admin user
list) is stamped by every path that actually hands an account a session:
password login, the 2FA second factor, a passkey assertion and the OIDC handoff
exchange. Following a verification link is not a login: it confirms the address
and starts no session, so a new account's first login is its first sign-in. For a 2FA
account the password step alone does not stamp it; `POST /auth/2fa/login` does,
once the second factor passes. A token refresh never stamps it: it renews a
session an earlier login established.

#### Last active

**Last active** (`users.last_active_at`, exposed as `lastActiveAt` in the admin
user list) answers what last login cannot once sessions persist for weeks: when
the account was last used. `middleware.RecordActivity` runs after
`AuthMiddleware` on every authenticated `/api/v1` request and calls
`AuthService.RecordActivity`, which writes at most once per
`service.ActivityGranularity` (five minutes) per account. An in-process map skips
the database inside that window; the `UPDATE` itself is conditional on the stored
value being older than the window, so several replicas do not multiply the
writes. Every login stamps it alongside `last_login_at`. Public paths, including
`/auth/refresh`, never stamp it — but the request a refreshed client makes next
does. A failed write is logged and never fails the request.

---

### Token Refresh

```
POST /api/v1/auth/refresh
```

**Request:**
```json
{
  "refreshToken": "eyJ..."
}
```

**200 OK:**
```json
{
  "accessToken": "eyJ...",
  "refreshToken": "eyJ...",
  "expiresIn": 900
}
```

The new pair stays on the **same session** — `session_id` is preserved, so refreshing never
looks like a new device.

**Rotation with a reuse grace.** The presented token is marked superseded, and stays usable
for `REFRESH_REUSE_GRACE` (default `30s`):

| Token presented | Result |
|---|---|
| Live | Rotated; a new pair is issued |
| Superseded less than the grace ago, session still live | Accepted; a new pair is issued, and any pair already issued keeps working |
| Superseded less than the grace ago, session ended | `401` — no new pair |
| Superseded longer than the grace ago | **Replay** — the whole session is revoked, `401` |
| Revoked outright (logout, password change, session revocation) | `401`, with no grace |

A session is ended once it holds no unrevoked, unexpired row — after a logout (which revokes
the whole session the token belongs to), a password change or reset, a session revocation,
eviction, or a detected replay. A superseded token never renews it.

The grace window is what lets two browser tabs (or a tab and the installed PWA) refresh at the
same instant without evicting each other. It applies only to rotation: `rotated_at` and
`revoked_at` are separate columns precisely so that signing out takes effect at once.

**Errors:** `401` invalid, expired, revoked, or replayed refresh token
(`code: invalid_refresh_token`). A client must treat
**only** `401` as "the session is over" — `429`, `5xx` and network errors are transient and
must be retried with the credentials kept. See
[SESSION_CONTRACT.md](./SESSION_CONTRACT.md#5-what-each-failure-means-to-a-client).

---

### Sessions

A session is one signed-in device, identified by the `session_id` carried in both tokens and
preserved across rotation. A user may hold up to `MAX_SESSIONS_PER_USER` (default **5**) live
sessions; signing in on a sixth device evicts the least recently used one rather than
rejecting the login.

```
GET    /api/v1/auth/sessions             list live sessions, most recently used first
DELETE /api/v1/auth/sessions/{sessionId} revoke one session
DELETE /api/v1/auth/sessions             revoke every session except the caller's
```

All three require authentication.

**200 OK** for the listing:
```json
{
  "sessions": [
    {
      "id": "uuid",
      "deviceLabel": "Safari on iPhone",
      "ipAddress": "203.0.113.7",
      "createdAt": "2026-08-21T09:00:00Z",
      "lastUsedAt": "2026-08-21T11:42:00Z",
      "expiresAt": "2026-08-28T09:00:00Z",
      "current": true
    }
  ],
  "maxSessions": 5
}
```

`deviceLabel` is derived from the User-Agent (`internal/service/devicelabel.go`) and is
advisory — a client controls its own User-Agent, so the label identifies a device to its owner,
never to the server. It is set when the session starts and **only replaced by a refresh whose
User-Agent names a recognisable device**: a client that sends none, or sends an HTTP library
default, renews its session without relabelling it "Unknown device".

Revocation is scoped to the authenticated user in SQL, so a session ID alone authorises
nothing: revoking another user's session answers `404`, exactly as an unknown ID does.
Revoking the current session signs that device out.

**Errors:** `401` not authenticated, `404` unknown session or another user's.

Sessions still end **everywhere at once** on a password change, a password reset, an admin
disabling the account, and account deletion.

---

### Password Change

```
POST /api/v1/auth/change-password
```
Requires authentication.

**Request:**
```json
{
  "currentPassword": "OldSecurePass1!",
  "newPassword": "NewSecurePass2!"
}
```

**204 No Content** on success. Every session is revoked, forcing re-login on all devices. The
access tokens go with them: the other device stops working on its next request, not when its
token expires.

The owner is mailed a **"Your password was changed"** notice; see
[security notices](#security-notices).

**Errors:** `401` wrong current password (`code: invalid_credentials` — the session is
untouched), `429` [password confirmation locked](#password-confirmation-lockout), `400` new
password fails the [password policy](#password-policy).

---

### Password Reset

```
POST /api/v1/auth/password-reset-request
POST /api/v1/auth/password-reset
```
Public. The request endpoint mails a single-use token, valid **1 hour**, to the address on
file, and always answers `204` so it cannot be used to probe which addresses exist.

**Reset request:**
```json
{
  "token": "token-from-the-email",
  "newPassword": "newsecurepassword",
  "twoFactorCode": "123456"
}
```

**204 No Content** on success. The password is replaced, all refresh tokens are revoked, and
a **"Your password was changed"** notice is mailed to the account address — the signal that
makes an unauthorised reset visible to the owner.

**A reset does not disable 2FA.** It used to, which made control of the mailbox sufficient
for a full account takeover: the same inbox that receives the reset link also received the
only thing standing between an attacker and the account. Instead, an account with 2FA
enabled must prove the second factor here as well:

- `twoFactorCode` accepts a **TOTP code or an unused recovery code**. Recovery codes are the
  self-service path when the authenticator is lost, so no administrator is needed in the
  normal case.
- The reset token is consumed **only on success**, so a missing or wrong code can be retried
  with the same link.
- Wrong codes count toward the shared [account lockout](#account-lockout), which bounds
  guessing.
- Only a user who has lost the authenticator *and* every recovery code needs an admin to
  clear the enrolment via `POST /admin/users/{userId}/reset-2fa`.

Clients should submit token and password first and prompt for the code after a
`two_factor_required` response.

**Errors:**

| Status | `code` | Meaning |
|---|---|---|
| `400` | — | Invalid, expired, or already-used token; password fails the length rules |
| `401` | `two_factor_required` | Account has 2FA enabled and no code was supplied |
| `401` | `invalid_two_factor_code` | The TOTP or recovery code was wrong |
| `429` | — | Too many failed attempts — the account is temporarily locked |

---

### Account Deletion

```
DELETE /api/v1/users/me
```
Requires authentication.

**Request:**
```json
{
  "password": "currentpassword"
}
```

**204 No Content** on success. Cascades to all user data (flights, licenses, etc.).

---

## Two-Factor Authentication (TOTP)

### Setup

```
POST /api/v1/auth/2fa/setup
```
Requires authentication. Returns `409` if 2FA is already enabled.

**200 OK:**
```json
{
  "secret": "BASE32SECRET",
  "qrUri": "otpauth://totp/NinerLog:pilot@example.com?..."
}
```

Display the QR code or secret for the user to add to their authenticator app. 2FA is **not yet active** — the user must verify a code first.

### Verify & Enable

```
POST /api/v1/auth/2fa/verify
```
Requires authentication.

**Request:**
```json
{ "code": "123456" }
```

**200 OK:**
```json
{
  "recoveryCodes": [
    "abc12-def34",
    "ghij5-klmn6",
    "..."
  ]
}
```

Returns **8 one-time recovery codes**. These should be stored securely by the user — they cannot be retrieved again and are bcrypt-hashed at rest.

### Login with 2FA

```
POST /api/v1/auth/2fa/login
```
Public endpoint. Called after a login returns `requiresTwoFactor: true`.

**Request (TOTP code):**
```json
{
  "twoFactorToken": "eyJ...",
  "code": "123456"
}
```

**Request (recovery code):**
```json
{
  "twoFactorToken": "eyJ...",
  "code": "abc12-def34"
}
```

Recovery codes are single-use — consumed upon successful verification.

**200 OK:** Full `AuthResponse` with access and refresh tokens.

### Disable 2FA

```
POST /api/v1/auth/2fa/disable
```
Requires authentication.

**Request:**
```json
{ "password": "currentpassword" }
```

**204 No Content.** Clears the TOTP secret and all recovery codes, and mails the owner a
[security notice](#security-notices). Wrong passwords count toward the
[password confirmation lockout](#password-confirmation-lockout).

### Secret storage

The server keeps each user's TOTP secret — the seed behind the QR code — because it
must compute the expected codes. Codes themselves are never stored, and recovery codes
are stored as bcrypt hashes.

Secrets are encrypted at rest with AES-256-GCM under `TOTP_ENCRYPTION_KEY` (base64,
32 bytes; `openssl rand -base64 32`) and stored as `enc:v1:` followed by the base64
nonce and ciphertext.

| Configuration | Startup |
| --- | --- |
| `TOTP_ENCRYPTION_KEY` set and valid | Secrets are encrypted at rest |
| `TOTP_ENCRYPTION_KEY` malformed | Refuses to start |
| Neither set, local mode | Refuses to start |
| `TOTP_ALLOW_PLAINTEXT=true`, no key, no encrypted secret stored | Starts; secrets stored unencrypted |
| No key, encrypted secrets stored (opt-out or not) | Refuses to start until the key they were encrypted with is set |
| OIDC mode | TOTP is not offered; the key is ignored |

**Adding a key to an existing deployment.** A secret stored without the `enc:v1:`
prefix is read as plaintext, so turning encryption on locks nobody out. On every
start with a key, the API encrypts any stored secret still in plaintext. The seed
is unchanged, so authenticator apps keep producing valid codes and nobody
re-enrols. The pass only rewrites a secret that is unchanged since it was read. It
is safe to interrupt; the next start finishes it. `GET /admin/config` reports
`totpSecretsEncrypted` and `totpPlaintextSecretCount`.

**Keep the key.** Once secrets are encrypted, the API cannot read them without the
same key. Losing or changing it, or starting without it, makes every enrolled user
unable to complete two-factor sign-in until an admin resets their 2FA
(`POST /admin/users/{userId}/reset-2fa`) or they use a recovery code. Store a copy
apart from the server and from the database backups; a backup restored elsewhere
needs the key too. There is no key rotation. The opt-out cannot stand in for a missing
key: once any secret is encrypted, local mode refuses to start without a key.

---

## Passkeys (WebAuthn)

Disabled unless `WEBAUTHN_RP_ID` is set; every endpoint returns **503** otherwise.
A successful passkey login counts as two-factor and skips the 2FA challenge.

Each ceremony is two requests — `options` (begin) then `verify` (finish) — bound
together by a **single-use ceremony handle** returned as `sessionId`.

### Adding a passkey

A passkey signs in without a password or 2FA code, so `register/options` asks for both
again before it starts a ceremony:

```json
{ "currentPassword": "currentpassword", "twoFactorCode": "123456" }
```

`twoFactorCode` is needed only when the account has 2FA enabled and takes a TOTP code or
an unused recovery code. Clients should send the password first and ask for the code after
a `two_factor_required` response.

| Status | `code` | Meaning |
|---|---|---|
| `400` | — | No `currentPassword` was sent |
| `401` | `invalid_credentials` | The password was wrong |
| `401` | `two_factor_required` | Account has 2FA enabled and no code was supplied |
| `401` | `invalid_two_factor_code` | The TOTP or recovery code was wrong |
| `429` | — | [Password confirmation](#password-confirmation-lockout) or the [account](#account-lockout) is locked |

Once the passkey is registered, the owner is mailed a [security notice](#security-notices).
Changing or resetting the password does not remove passkeys; that notice says how many can
still sign in.

### Ceremony state

Ceremony state lives in the `webauthn_sessions` table, not in process memory, so
`options` and `verify` may be served by different instances and a ceremony
survives a restart of the process that started it.

```
options:  handle  = 16 bytes from crypto/rand, base64url (no padding)
          id_hash = sha256(handle)
          INSERT (id_hash, user_id, ceremony, data, expires_at = now() + TTL)
          → handle returned to the client as sessionId

verify:   DELETE FROM webauthn_sessions
           WHERE id_hash = sha256(sessionId)
             AND ceremony = $ceremony
             AND expires_at > now()
          RETURNING user_id, data
          0 rows → reject   1 row → verify the attestation/assertion
```

Properties this buys:

- **Exactly-once.** `DELETE ... RETURNING` consumes the row in one statement, so
  two racing `verify` calls cannot both proceed — there is no read-then-delete
  window, across replicas or within one process.
- **Unusable when expired.** The `expires_at > now()` predicate is checked on
  every read, so a stalled cleanup job can never make a stale challenge usable.
- **Nothing usable at rest.** Only `sha256(handle)` is stored; a database dump or
  read-only SQL injection yields no ceremony state. The raw handle is never logged.
- **Ceremony-bound.** A registration handle presented to `login/verify` is
  rejected, and vice versa.
- **User-scoped registration.** `register/verify` additionally requires the
  session's `user_id` to match the authenticated caller, so a stolen registration
  handle cannot attach a credential to a different account.

Expired, already-consumed, wrong-ceremony, wrong-user and never-issued handles all
return the **same** 400 — the failure modes are deliberately indistinguishable.

### Concurrent ceremonies

Sessions are keyed by handle rather than by user, so one user may hold several
ceremonies open at once (a registration on a laptop and a login on a phone) and
complete them in any order.

Open ceremonies per user are capped at `WEBAUTHN_MAX_OPEN_CEREMONIES`. Exceeding
the cap evicts the **oldest**, never rejects the newest, so a user who abandoned
earlier attempts is never locked out of the one they are making now. Discoverable
(usernameless) login has no user at `options` time, so its rows are not covered by
the cap — they are bounded by the `auth` rate limit, the TTL, and the cleanup tick.

### Endpoints

| Endpoint | Auth | Notes |
|---|---|---|
| `POST /api/v1/auth/webauthn/register/options` | Bearer | Takes `currentPassword`, `twoFactorCode` with 2FA → `sessionId` + `publicKey` |
| `POST /api/v1/auth/webauthn/register/verify` | Bearer | Takes `sessionId`, `response`, optional `label` |
| `POST /api/v1/auth/webauthn/login/options` | Public | Omit `email` for discoverable login |
| `POST /api/v1/auth/webauthn/login/verify` | Public | Takes `sessionId`, `response` → token pair |
| `GET /api/v1/auth/webauthn/credentials` | Bearer | List registered passkeys |
| `DELETE /api/v1/auth/webauthn/credentials/{id}` | Bearer | Revoke a passkey |

Clients must hold `sessionId` in memory for the duration of the ceremony and send
it back with `verify`. It is single-use and short-lived, so it must **not** be put
in `localStorage` or `sessionStorage`.

### Configuration

| Variable | Default | Notes |
|---|---|---|
| `WEBAUTHN_RP_ID` | — | Relying Party ID; unset disables passkeys entirely |
| `WEBAUTHN_RP_NAME` | `NinerLog` | Display name shown by the authenticator |
| `WEBAUTHN_RP_ORIGINS` | `CORS_ORIGIN` | Comma-separated allowed origins |
| `WEBAUTHN_SESSION_TTL` | `5m` | Ceremony lifetime; also used as the client-side timeout, so a stored challenge never outlives the browser prompt |
| `WEBAUTHN_MAX_OPEN_CEREMONIES` | `10` | Per-user cap, oldest evicted |

A background tick deletes expired rows every 5 minutes. That is hygiene only —
correctness rests on the `expires_at` predicate above, not on the sweep running.

---

## Protected Routes

All endpoints except the following require a valid access token in the `Authorization` header:

| Public Endpoint | Description |
|---|---|
| `POST /api/v1/auth/register` | Registration |
| `POST /api/v1/auth/login` | Login |
| `POST /api/v1/auth/refresh` | Token refresh |
| `POST /api/v1/auth/2fa/login` | 2FA login |
| `GET /api/v1/auth/providers` | Which sign-in methods this server offers |
| `GET /api/v1/auth/oidc/authorize` | Start an OIDC login (503 in local mode) |
| `GET /api/v1/auth/oidc/callback` | OIDC provider redirect target (503 in local mode) |
| `POST /api/v1/auth/oidc/exchange` | Redeem the OIDC handoff code (503 in local mode) |
| `GET /api/v1/legal` and below | [Legal documents](./LEGAL_DOCUMENTS.md) and their changes |
| `GET /api/v1/airports/search` | Airport search |
| `GET /api/v1/airports/:icaoCode` | Airport lookup |

**Header format:**
```
Authorization: Bearer eyJhbGciOiJIUzI1NiIs...
```

**401 responses** — all carry `"code": "session_invalid"`:
- `{"error": "Authentication required"}` — missing or malformed header
- `{"error": "Invalid or expired token"}` — token validation failed
- `{"error": "Session ended, please sign in again"}` — the token is well-formed and unexpired,
  but its session has been revoked or the account is disabled or deleted

A 401 with any other `code` refused a credential sent in the request body (a password, passkey,
sign-in code or backup provider key), not the session — see
[SESSION_CONTRACT.md](./SESSION_CONTRACT.md#5-what-each-failure-means-to-a-client).

**503 response:**
- `{"error": "Session state unavailable"}` — the session state could not be read. This is not a
  revocation and must not be treated as one; retry, keeping the credentials.

Every authenticated request re-checks the token's session against the database, so a sign-out,
a password change, an admin disable or a revoked device takes effect immediately rather than
after the access token's 15 minutes. See [SESSION_CONTRACT.md](./SESSION_CONTRACT.md).

---

## Session configuration

| Variable | Default | Meaning |
|---|---|---|
| `MAX_SESSIONS_PER_USER` | `5` | Live sessions kept per user; the least recently used is evicted beyond it |
| `REFRESH_REUSE_GRACE` | `30s` | How long a superseded refresh token stays usable |

An unparseable or non-positive value falls back to the default. Both are reported by
`GET /api/v1/admin/config`, alongside `activeSessions` on `GET /api/v1/admin/stats`.

---

## Rate Limiting

In-memory per-IP rate limiting (respects `X-Real-IP` / `X-Forwarded-For` from trusted proxies).

| Endpoint Group | Limit |
|---|---|
| Auth endpoints (`/auth/*`) | 10 requests / minute |
| OIDC login + `/auth/providers` | 60 requests / minute |
| Admin endpoints (`/admin/*`) | 30 requests / minute |

OIDC gets its own budget because one sign-in costs three requests (authorize,
callback, exchange), which would exhaust the 10/min auth bucket after three
logins from a single NAT address.

**429 Too Many Requests:**
```json
{ "error": "Too many requests, please try again later" }
```

Set `DISABLE_RATE_LIMIT=true` to disable (testing only).

---

## Account Lockout

Protection against brute-force login attacks:

- **Threshold:** 5 consecutive failed login attempts
- **Lock duration:** 15 minutes
- **Reset:** a completed login resets the counter to 0. For an account with 2FA that means
  the second factor: a correct password alone leaves the count as it is, so re-entering
  the password does not buy more code guesses.
- **After a lock expires** the count restarts at 1, so one more failure does not lock the
  account again straight away.

The counter is shared across every place a credential is checked — password login, the 2FA
challenge, and the two-factor step of a [password reset](#password-reset) — so an attacker
cannot get extra guesses by switching endpoints. Every 2FA code is counted before it is
checked, in one conditional `UPDATE`, so parallel requests cannot get past the threshold
either.

Locked accounts receive `429` with `"Account temporarily locked..."`. An admin can unlock accounts via `POST /api/v1/admin/users/{userId}/unlock`.

### Password confirmation lockout

Changing the password or email address, disabling 2FA, deleting the account and adding a
passkey ask a signed-in user for their password again. Those checks have a counter of their
own, shared between them (`users.reauth_failed_attempts`, `users.reauth_locked_until`):

- **Threshold:** 5 wrong passwords in a row lock all of these operations for 15 minutes,
  with `429`.
- **Reset:** a correct password, the lock expiring, or an admin unlock.
- **Separate from the login lockout** in both directions: failed logins from outside do not
  stop a signed-in owner from changing their password, and guesses inside a session do not
  stop the owner from signing in elsewhere.

`auth_reauth_attempts_total` counts the outcomes.

---

## Security notices

Mailed to the account owner, in their preferred language. A failed send never fails the
operation.

| Event | Sent to |
|---|---|
| Password changed in the settings, or reset | The account address |
| Email address changed | The **previous** address, if it was verified |
| 2FA disabled by the user | The account address |
| 2FA cleared by an admin | The account address |
| Passkey added | The account address |

---

## Admin Access

Admin rights are a per-account flag, `users.is_admin` (migration 78). Any number of accounts
can hold it. An account is an admin when its email address is **verified** and either:

- it carries the flag, or
- its email matches the `ADMIN_EMAIL` environment variable (case-insensitive) — the
  *bootstrap admin*.

`ADMIN_EMAIL` is how a fresh installation gets its first admin, and how an operator who has
lost every admin account gets back in. The API writes the flag onto the bootstrap account:

- at startup, onto the verified, enabled account whose email matches `ADMIN_EMAIL`;
- on that account's first admin request, when it registered or verified after startup.

Each write records a `bootstrap_admin` entry in the audit log. Once the flag is set,
`ADMIN_EMAIL` can be removed and the account stays an admin.

### Granting and revoking

An **active admin** is a verified, enabled account that carries the flag or holds the
`ADMIN_EMAIL` address. `isAdmin` everywhere — `/users/me`, the user listing, its filter and
`adminCount` — uses this definition.

| Method | Path | Result |
|---|---|---|
| `POST` | `/admin/users/{userId}/grant-admin` | `200`; idempotent. `409` when the target's email is unverified or the account is disabled — checked in the same statement that sets the flag. `404` for an unknown account. |
| `POST` | `/admin/users/{userId}/revoke-admin` | `200`; idempotent, and an admin may revoke their own rights. `409` when the target holds the `ADMIN_EMAIL` address, or is an active admin and no other active admin would remain. `404` for an unknown account. |

Each records `grant_admin` / `revoke_admin` in the audit log only when the flag actually
changed. Revoke, disable, delete and an admin's own email change lock the target and every
admin row (flagged accounts and the `ADMIN_EMAIL` holder) in one statement, in id order, for
the whole check-and-write, so concurrent requests
cannot leave the instance without an active admin, and a repeated revoke is a no-op rather
than a conflict.

### Protected accounts

| Action | `ADMIN_EMAIL` account | Admin account |
|---|---|---|
| `POST /admin/users/{userId}/disable` | `409` | Disabled and unflagged in one transaction (`revoke_admin`, `reason: disable_user`); `409` when it is the last active admin. Re-enabling does not restore the flag. |
| `DELETE /admin/users/{userId}` | `409` | Deleted in the same transaction as the check (`revoke_admin`, `reason: delete_user`); `409` when it is the last active admin. |
| `POST /admin/users/{userId}/reset-2fa` | `409`, unless the caller is the account itself | Allowed. |
| `PATCH /users/me` changing your own email | Allowed when another active admin remains | `409` when it is the last active admin — the new address starts unverified, and an unverified account is not an admin. Checked under the same lock as revoke. |

The `delete_user` entry (and `revoke_admin`, when the account was an admin) is written in the
same transaction as the delete, before the row goes; the target reference becomes `NULL` with
the account, and `details` keeps only its former id as `deletedUserId`. Admin delete runs its own `DELETE FROM users`; like
self-deletion it relies on the `ON DELETE CASCADE` foreign keys for tokens and content, and the
integration test asserts both delete paths leave no tokens behind. The `ADMIN_EMAIL` account is matched only when
its address is verified; an unverified account holding that address is an ordinary account.
Unlock and enable are always allowed. An account deleting itself through `DELETE /users/me` is
not restricted — a pilot can always leave with their data; if that removes the last admin, set
`ADMIN_EMAIL` to a verified account and restart.

### Listing and counting

Every `GET /admin/users` row carries:

- `isAdmin` — the account is an admin right now (verified, flag or `ADMIN_EMAIL`);
- `isBootstrapAdmin` — the verified `ADMIN_EMAIL` holder;
- `adminFlag` — the stored flag. It is set without `isAdmin` when a flagged admin changed
  their address and has not verified it yet; the flag can still be revoked, and comes back
  into force on verification otherwise.

`?isAdmin=true|false` filters on `isAdmin`. `GET /admin/config` reports `adminCount` (active
admins; omitted when the count fails) and `adminEmailConfigured`. `GET /users/me` reports
`isAdmin` for the caller.

The flag is operator state: it is not part of the JSON export, and a restore never sets it.

### Upgrading from `ADMIN_EMAIL`-only installations

No action is needed. Migration 78 adds the column with every account unflagged; the first
startup with `ADMIN_EMAIL` still set flags the existing admin account. From then on, grant
further admins from the console. Removing `ADMIN_EMAIL` afterwards is optional; keeping it
keeps that account non-revocable.

### Admin endpoints

Admin endpoints require both a valid access token and admin status. Non-admin users receive `403 "Admin access required"`.

| Method | Path | Description |
|---|---|---|
| `GET` | `/admin/stats` | System statistics |
| `GET` | `/admin/users` | List users (search, `isAdmin` filter, pagination) |
| `POST` | `/admin/users/{userId}/disable` | Disable account |
| `POST` | `/admin/users/{userId}/enable` | Enable account |
| `POST` | `/admin/users/{userId}/unlock` | Unlock locked account |
| `POST` | `/admin/users/{userId}/grant-admin` | Grant admin rights |
| `POST` | `/admin/users/{userId}/revoke-admin` | Revoke admin rights |
| `POST` | `/admin/users/{userId}/reset-2fa` | Force-reset 2FA (last resort — authenticator *and* all recovery codes lost). Clears the secret and recovery codes, ends every session the user holds, and mails the user a notice that their second factor was removed |
| `GET` | `/admin/audit-log` | View audit log |
| `GET` | `/admin/config` | View runtime config |
| `POST` | `/admin/maintenance/cleanup-tokens` | Purge expired tokens |
| `POST` | `/admin/maintenance/smtp-test` | Send test email |
| `POST` | `/admin/maintenance/trigger-notifications` | Trigger notification check |
| `POST` | `/admin/announcements` | Create announcement |
| `DELETE` | `/admin/announcements/{id}` | Delete announcement |

All admin actions are recorded in the `admin_audit_log` table.

---

## Security Hardening

**Password storage:** bcrypt, cost factor 12.

**Token storage:** Refresh tokens and password-reset tokens are stored as SHA-256 hashes — the plain tokens only exist client-side.

**Security headers** (all responses):
- `X-Content-Type-Options: nosniff`
- `X-Frame-Options: DENY`
- `Referrer-Policy: strict-origin-when-cross-origin`
- `Strict-Transport-Security: max-age=31536000; includeSubDomains`

**HTTP server timeouts:**
- Read: 30s, Write: 60s, Header read: 10s, Idle: 120s
- Max header size: 1 MB, Max multipart: 10 MB
