# HTTP API

This document describes the HTTP API surface, the OpenAPI-first workflow that defines it,
and how routes are registered, generated, and secured. For authentication mechanics
(tokens, 2FA, WebAuthn, lockout), see [AUTHENTICATION.md](./AUTHENTICATION.md).

## OpenAPI-first contract

`api-spec/openapi.yaml` is the **single source of truth** for the HTTP contract
(OpenAPI 3.1). Server-side Go types and route registration are generated from it; you do
not hand-write request/response structs or routing tables.

```mermaid
flowchart TD
    SPEC["api-spec/openapi.yaml<br/><i>edit this first</i>"]
    SPEC -->|"scripts/generate-server-types.sh (oapi-codegen)"| GEN["internal/api/generated/"]
    GEN --> T["types.go — request/response models"]
    GEN --> S["server.go — ServerInterface + RegisterHandlersWithOptions"]
    GEN --> SP["spec.go — embedded spec"]
    GEN --> G["generate.go — //go:generate directive"]
```

- `internal/api/generated/generate.go` carries `//go:generate bash
  ../../scripts/generate-server-types.sh`, so `go generate ./...` (or `make generate`)
  regenerates the package.
- The generator first transpiles the 3.1 spec to a 3.0-compatible temporary file
  (because `oapi-codegen` does not support some 3.1 constructs such as
  `type: [string, 'null']`), then runs `oapi-codegen`.
- **Never hand-edit files in `internal/api/generated/`.** Change the spec and regenerate.
- The generator is pinned (`OAPI_CODEGEN_VERSION` in `scripts/generate-server-types.sh`).
  Bump it in its own PR, with the regenerated output committed alongside it.

### The generated-code gate

`internal/api/generated/` is committed, and CI's **Generated Code Check** regenerates it and
fails the PR on any difference. A spec change therefore ships with its regenerated code in the
same commit, and the Docker image published from `main` is always built from a tree whose
generated code matches its spec.

`spec.go` embeds the spec as base64 over a raw DEFLATE stream, and that compression is not
reproducible across platforms: the same spec, the same Go version and the same `oapi-codegen`
version produce different bytes on `linux/amd64` than on `darwin/arm64`. `types.go` and
`server.go` are byte-identical across both. So `scripts/generate-server-types.sh` decodes the
existing `spec.go` (via `scripts/spec-blob.py`) and keeps it whenever the spec it encodes is
unchanged — regeneration is a no-op unless the spec actually changed, on any platform.

Note that the embedded spec is pruned to what is reachable from `paths:`; a component schema
that nothing references does not appear in it, and adding one produces no diff.

### Keeping the frontend in sync

API changes affect the separate `ninerlog-frontend` repository, which generates its own
client from the same spec. After changing `api-spec/openapi.yaml`, regenerate both:

```bash
# in ninerlog-api
make generate                # or: bash scripts/generate-server-types.sh
# in ninerlog-frontend
bash scripts/generate-api-client.sh
```

## How a handler maps to the spec

`internal/api/generated/server.go` declares a `ServerInterface` with one method per
OpenAPI operation. `internal/api/handlers.APIHandler` implements that interface — each
operation is a method on `APIHandler` (organised across files like `flight.go`,
`auth.go`, `license.go`, …). `APIHandler` aggregates every service, so handlers stay thin:
extract `userID` from context, bind/validate the request, call a service, map the result
or sentinel error to a status code.

Routes are wired in `registerAPI` (`cmd/api/router.go`):

```go
api := router.Group("/api/v1")
api.Use(middleware.AuthMiddlewareWithState(jwtManager, /* public path allow-list */, authService.AccessTokenState))
api.Use(middleware.RecordActivity(authService.RecordActivity)) // users.last_active_at, throttled
api.Use(generalRateLimit)                                                     // every route
api.Use(middleware.RateLimitByPath(expensiveRateLimit, /* exports, previews */))
api.Use(middleware.RateLimitByPathWithQueryParam(searchRateLimit, "/flights", "q"))
api.Use(middleware.RateLimitByPath(authRateLimit, /* /auth paths */))
api.Use(middleware.RateLimitByPath(adminRateLimit, /* /admin paths */))
generated.RegisterHandlersWithOptions(api, apiHandler, generated.GinServerOptions{...})
```

That generated call is the entire route table. **Every** route is declared in
`api-spec/openapi.yaml` and served under `/api/v1` — including the ones that are not JSON
APIs, such as the browser-facing OIDC redirects (`GET /auth/oidc/authorize`,
`GET /auth/oidc/callback`), which are declared with their `302` and `Location` header. The
frontend and the iOS app both generate their client from the spec, so a route missing from it
is a feature no app can reach.

`make route-check` (`scripts/check-routes.py`, also a CI job) enforces this: it resolves every
route registered outside `internal/api/generated/` and fails if one is absent from the spec or
mounted outside `/api/v1`. Only `GET /health` and `GET /metrics` sit outside, and they are
listed there with the reason.

## Base path, versioning, and non-API routes

- All business endpoints are under **`/api/v1`**.
- Non-versioned operational routes registered directly on the router:
  - `GET /health` — liveness/readiness check (used by the Docker healthcheck).
  - `GET /metrics` — Prometheus metrics (when metrics are enabled). See
    [METRICS.md](./METRICS.md).

## Security model

- **JWT bearer authentication** (`bearerAuth` in the spec). Clients send the access
  token in the HTTP `Authorization` request header using the `Bearer` scheme;
  `middleware.AuthMiddleware` validates the token and stores the `userID` on the Gin
  context. It also checks the token's session against the database on every request: a
  revoked session, a disabled account and a deleted account each answer `401`, and a state
  that cannot be read answers `503` rather than being mistaken for a revocation. See
  [SESSION_CONTRACT.md](./SESSION_CONTRACT.md).
- **Public allow-list** — auth endpoints (register, login, refresh, password reset, email
  verification) and a few read-only lookups (airport search/lookup, public announcements)
  are exempt from auth via the allow-list passed to the middleware.
- **Rate limiting** — layered, and all of it skipped when `DISABLE_RATE_LIMIT=true`:
  | Limiter | Budget | Applies to | Keyed by |
  |---|---|---|---|
  | `general` | 120/min | every `/api/v1` route | user ID (IP when unauthenticated) |
  | `search` | `SEARCH_RATE_LIMIT_PER_MINUTE`, default 60/min | `GET /flights` **with** a `q` parameter | user ID |
  | `expensive` | 15/min | `/exports/pdf`, `/custom-currency/preview`, `/reports/custom/preview`, `/reports/custom/{id}/export`, `/imports/*`, and **writes** to `/…/files*` | user ID |
  | `file_read` | `FILE_READ_RATE_LIMIT_PER_MINUTE`, default 90/min | **reads** of `/…/files*` | user ID |
  | `auth` | 10/min | login, register, refresh, password reset, 2FA, WebAuthn | client IP |
  | `admin` | 30/min | `/admin/*` and user state changes | client IP |
  | `sign` | 20/min | `/sign/*` public signing links | client IP |
  | `signature_email` | 10/min | `/signatures`, `/resend` | client IP |

  Limiters stack: a request can be rejected by any that covers it, so plain
  `GET /flights` carries only `general` while `GET /flights?q=…` carries both
  `general` and `search`. Rejections are reported per limiter — see
  [METRICS.md](./METRICS.md#rate-limiting-metrics).
- **Admin authorization** — admin endpoints additionally require the caller to be an
  admin: a verified account carrying the `is_admin` flag, or holding the `ADMIN_EMAIL`
  bootstrap address. See [AUTHENTICATION.md](./AUTHENTICATION.md#admin-access).
- **Trusted proxies & forwarded IPs** are configured so client IPs are read correctly
  behind a reverse proxy.
- **Security headers** are added to every response.

Errors are returned as JSON with an appropriate status code; internal error details are
never leaked to clients.

## Idempotent writes

Every authenticated `POST`, `PUT`, `PATCH` and `DELETE` accepts an optional
`Idempotency-Key` request header. It exists for clients that queue writes while offline:
when a `POST /flights` commits and the response is lost, the client cannot distinguish
"not applied" from "applied but unacknowledged", and retrying blindly produces a
duplicate logbook entry.

It is **opt-in per request**. Without the header a request takes exactly the path it took
before the feature existed, which is why the current frontend is unaffected.

`middleware.IdempotencyMiddleware` implements it, backed by `service.IdempotencyService`
and the `idempotency_keys` table (see [DATA_MODEL.md](./DATA_MODEL.md)). It is registered
after `AuthMiddleware` (records are keyed per user) and after the rate limiters (a
throttled request must not consume a key). Like auth and rate limiting, it is a
cross-cutting transport concern, so it is described in the spec's `info.description`
rather than repeated as a parameter on all ~60 mutating operations — which would change
every generated handler signature, and every generated client method, for a header the
handlers never read.

| Situation | Response |
|---|---|
| No header | Unchanged behaviour; nothing is stored |
| First request with a key | Executes normally; status + body are stored for 24 h |
| Retry, same key and payload | Original status and body verbatim, plus `Idempotency-Replayed: true` |
| Retry while the first is still running | `409` with `Retry-After: 1` |
| Same key, different payload | `422` |
| Retry of a request whose response was too large to store | `409` |
| Malformed key (empty, >255 chars, non-printable-ASCII) | `400` |
| Replay store unreachable | `503`, request not executed |

Details worth knowing:

- **Scope.** Keys are per user, so two pilots can pick the same client-side key.
  Unauthenticated endpoints (login, registration, password reset) ignore the header:
  there is no user to key a record by, and repeating them is not a logbook-integrity
  problem. A client may therefore set the header unconditionally.
- **Fingerprinting.** The stored record carries a SHA-256 of the method, path+query and
  request body, which is what makes the `422` above possible. Bulk payloads — multipart
  uploads, `POST /users/me/data`, anything sent chunked — are fingerprinted by method and
  path only; the replay guarantee is unaffected, only the mismatch diagnostic weakens.
- **4xx responses are stored** and replayed: a validation failure is a deterministic
  verdict on the request. **5xx responses and panics release the key**, because a server
  error says nothing about whether the write landed and the client must stay free to
  retry.
- **Failure mode is closed.** If the store is unreachable the request is refused rather
  than executed without the guarantee the client asked for.
- **Retention and recovery.** Records expire after `IDEMPOTENCY_TTL` (24 h) and are swept
  hourly. A claim whose request died without finalizing becomes claimable again after
  `IDEMPOTENCY_LEASE` (60 s), so a crashed process cannot wedge a key for a whole day.

| Variable | Default | Meaning |
|---|---|---|
| `IDEMPOTENCY_TTL` | `24h` | How long a key stays replayable |
| `IDEMPOTENCY_LEASE` | `60s` | How long an in-progress claim is honoured before takeover (must exceed the 15 s request timeout) |
| `IDEMPOTENCY_MAX_RESPONSE_BYTES` | `262144` | Largest response body stored for replay |

Outcomes are counted in `idempotency_requests_total` — see
[METRICS.md](./METRICS.md#idempotency-metrics).

## Partial updates (JSON Merge Patch)

`PUT`/`PATCH` request bodies whose schema has nullable properties follow
[RFC 7386](https://www.rfc-editor.org/rfc/rfc7386) semantics field-by-field:

| Field in the request body | Effect |
|---|---|
| Omitted | Left unchanged |
| `null` | Cleared (set to database `NULL`) |
| A value | Set to that value |

This applies to `PUT /flights/{flightId}`, `PATCH /aircraft/{aircraftId}`,
`PATCH /credentials/{credentialId}` and `PATCH /licenses/{licenseId}/class-ratings/{ratingId}` —
the update endpoints whose spec schema has properties typed `[T, 'null']`. Fields that are
required or non-nullable in the spec (e.g. `aircraftReg`, `issueDate`) are ordinary optional
partial-update fields: omitted leaves them unchanged, and they cannot be nulled because the
domain doesn't allow it.

Server-side, a nullable field is generated as `nullable.Nullable[T]`
(`github.com/oapi-codegen/nullable`) instead of `*T`, via `x-go-type`/`x-go-type-import` on the
property in `api-spec/openapi.yaml`. This is what lets the handler distinguish "absent" from
"present and null" — a plain `*T` cannot represent that distinction, since both unmarshal to
`nil`. `internal/api/handlers/nullable.go` has the shared `applyNullable` helper handlers use to
apply this to a model field.

Before this, `null` in a request body was silently treated as "omitted" (`*T` can't tell them
apart), so nullable fields could not be cleared through the API at all, and two per-field
workarounds existed instead: sending `""` to a text field, and the literal string `"null"` for
`Flight.launchMethod`. Both are retired now that real `null` works; `launchMethod` accepts only
`winch`, `aerotow`, `self-launch`, `car` or `bungee` in the spec's `enum`, and `null` clears it
like any other nullable field.

## Delta sync (`updatedSince`)

`listFlights`, `listAircraft`, `listContacts`, `listCredentials` and `listLicenses` accept
an optional `updatedSince` query parameter — an RFC 3339 date-time. It returns only the
records whose `updatedAt` is **strictly after** that instant, so a client that has already
pulled a logbook can ask "what changed since?" instead of paging the whole thing again.

Like `Idempotency-Key`, it is opt-in: omit it and the endpoint behaves exactly as before.

```
GET /api/v1/flights?updatedSince=2026-08-05T10:08:45.123456Z&page=1&pageSize=100
```

- **Strictly after, full precision.** A client stores the highest `updatedAt` it has seen
  and replays it as the next watermark; because the comparison excludes equality, that
  record is not returned a second time. The comparison uses the full timestamp, unlike the
  `q=updatedAt>YYYY-MM-DD` grammar, which is day-granular and only exists on `listFlights`.
- **Take the watermark from the records you received**, not from a local clock — a client
  clock ahead of the server's would skip changes permanently.
- **Composes with the other filters**, which are ANDed as usual:
  `?updatedSince=…&aircraftReg=D-EABC` is "changes to that aircraft's flights".
- **Pages as usual**, and on the paginated endpoints (`/flights`, `/aircraft`) the
  `pagination.total` counts the delta, not the whole collection.
- **Deletions are reported separately.** A removed record simply stops appearing here;
  `GET /sync/deletions` (below) is what tells a client the id is gone.
- **Accepted spellings.** An RFC 3339 date-time, with or without sub-second precision and
  in any offset (`…Z`, `…+02:00`); or a bare `YYYY-MM-DD`, read as midnight UTC on that
  date. An empty `?updatedSince=` is treated as if the parameter were omitted. Anything
  else is rejected with `400` rather than ignored — silently returning the full list would
  look to a sync client exactly like "everything changed".

Queries are served by the `(user_id, updated_at DESC)` indexes added in migration
`000053` (see [DATA_MODEL.md](./DATA_MODEL.md)).

## Deletions (`GET /sync/deletions`)

`updatedSince` can only ever report records that still exist, so a deleted flight just
stops appearing and a client mirroring the logbook keeps it forever. This endpoint closes
that gap: it reports what was deleted, against the same watermark.

A full sync pass is therefore two calls per collection plus one:

```
GET /api/v1/flights?updatedSince=<watermark>      → upserts
GET /api/v1/sync/deletions?since=<watermark>      → removals
```

```json
{
  "data": [
    { "entity": "flight", "id": "660e8400-…", "deletedAt": "2026-08-05T11:12:13.456789Z" }
  ],
  "pagination": { "page": 1, "pageSize": 100, "total": 1, "totalPages": 1 },
  "retentionDays": 90,
  "watermarkExpired": false
}
```

- **Covers** flights, aircraft, contacts, credentials and licenses — everything a sync
  client mirrors. Narrow with `entity=flight`; an unrecognised value is a `400`, because
  an empty feed would read as "nothing was deleted".
- **Oldest first**, so a client can page forward and advance its watermark as it goes.
  `since` is strictly-after, matching `updatedSince`, so replaying the last `deletedAt`
  returns nothing. It is **required**: a deletions feed with no watermark is unbounded.
- **Paged** — `DELETE /users/me/data?scope=flights` writes one tombstone per flight. Default page
  size 100, maximum 500; the response echoes the size actually applied.
- **Retention is bounded** (`TOMBSTONE_RETENTION`, default 90 days). When `since` predates
  the horizon, swept tombstones may be missing, so the response sets
  `watermarkExpired: true` and the client must fall back to a full ID-set reconciliation.
  That flag is the whole reason bounded retention is safe — without it a client offline
  past the horizon would resync incrementally and silently keep deleted records.

Tombstones are written by `AFTER DELETE` triggers on the five tables (migration `000054`),
not by the Go repositories. That is deliberate: deletions reach the database by several
independent routes — the multi-table wipe behind `DeleteAllUserData`
(`UserContentRepository`), the admin user delete, and `ON DELETE CASCADE` — and a
trigger cannot be forgotten by a future caller, nor can it
fail after a delete the client was told succeeded. Deleting a whole **account** records
nothing: there is no client left to inform. See [DATA_MODEL.md](./DATA_MODEL.md).

## Endpoint catalogue

The spec defines the operations below, grouped by tag. This is a high-level map — consult
`api-spec/openapi.yaml` for exact request/response schemas, parameters, and status codes.

### Authentication
Registration, email verification (+ resend), login, token refresh, session management,
change/reset password, TOTP 2FA (setup/verify/disable/login), and WebAuthn (register/login
options + verify, list and delete credentials).

`POST /auth/register` answers `403` with `code: registration_disabled` when the operator
sets `REGISTRATION_ENABLED=false`; `GET /auth/providers` reports the same state as
`registrationEnabled`.

Sessions are first-class: `GET /auth/sessions` lists the user's signed-in devices,
`DELETE /auth/sessions/{sessionId}` ends one, and `DELETE /auth/sessions` ends all but the
caller's. A user holds up to `MAX_SESSIONS_PER_USER` (default 5) concurrent sessions, and
`POST /auth/refresh` rotates within a session rather than starting a new one. The rules that
clients must follow — in particular that **only a 401 means the session is over** — are
binding and live in [SESSION_CONTRACT.md](./SESSION_CONTRACT.md).

`GET /auth/providers` is a public capability probe reporting which authentication mode
the server runs in. On a deployment with `OIDC_ISSUER` set, every local-credential
operation in this group answers **503** and the OIDC endpoints take over —
`GET /auth/oidc/authorize`, `GET /auth/oidc/callback` (both 302 redirects, opened in a
system browser rather than called from a generated client) and `POST /auth/oidc/exchange`. `POST /auth/refresh` and `POST /auth/logout` behave the
same in both modes. See [OIDC.md](./OIDC.md).

### Users
`GET/PATCH/DELETE /users/me`, notification preferences and history, baseline
(`GET/PUT/DELETE /users/me/baseline`), personal statistics, and account-data deletion.
In OIDC mode `PATCH /users/me` refuses `name` and `email` with 403 (the provider owns
them) and `DELETE /users/me` confirms with `confirmEmail` instead of `password`.
`PATCH /users/me` also carries the display preferences (`timeDisplayFormat`, `dateFormat`,
`clockFormat`, `logbookTerms`, `decimalSeparator`, `preferredLocale`, the recency toggles, and `flightListColumnMode` /
`flightListColumns` for the flights-list columns). An unrecognised value for any of these
is ignored rather than rejected, and the response always echoes what was stored.
`homeAirport` is the exception: it accepts an ICAO, national or IATA code, is checked
against the airport database and stored as the database identifier (`kpao` → `KPAO`,
`fra` → `EDDF`); an unknown code is a 400 with `code: unknown_airport`. An empty string
clears it; `null` is ignored like an absent field.

### Licenses
CRUD on `/licenses`, per-license statistics and currency, and nested class ratings
(`/licenses/{id}/ratings`). `GET /licenses` accepts `updatedSince`.
`/licenses/{id}/privileges` holds authorisations on a licence (`GET`, `POST`, and `PATCH` /
`DELETE` on `/{privilegeId}`). The one `kind` is `UL_PASSENGER_AUTH`, the German ultralight
passenger authorisation (LuftPersV §84a).

`issuingCountry` (ISO 3166-1 alpha-2, normalised to upper case; JSON `null` or a blank value
on `PATCH` clears it; anything else is a `400`) names the state that issued the licence. It is
never inferred. After a create or patch the licence rule registry runs: if any of the user's
licences now requires strict logbook mode and the user is not strict, strict mode is switched
on with a `licence` event. See [DOMAIN.md](./DOMAIN.md#strict-logbook-mode-and-the-flight-audit-trail).

### Aircraft
CRUD on `/aircraft`. `GET /aircraft` is paginated and accepts `updatedSince`. `registration`
is normalised on write into the canonical notation of its state of registry (`pkg/registration`);
see [AIRCRAFT_REGISTRATIONS.md](./AIRCRAFT_REGISTRATIONS.md). `ulKind` is kept only when
`aircraftClass` is `ULTRALIGHT` and silently cleared otherwise; an unknown kind is a `400`
(`Invalid ultralight kind`). Class ratings take the same `ulKind` on `POST` and `PATCH
/licenses/{id}/ratings`, without the aircraft-only `THREE_AXIS_MOTORGLIDER`.
`maxTakeoffMassKg` (1–1,000,000, nullable) records the aircraft's MTOM; out of range is a `400`
(`Invalid maximum take-off mass`).
`validFrom` / `validTo` (calendar dates, inclusive, nullable = open-ended) record when the
registration identified this airframe, so one registration can appear on several fleet
entries — N123AB as a C172 until 2019, as a PA-16 since. `POST` and `PATCH` return `409` when
another entry with the same registration has an overlapping range (two open-ended entries
always overlap), and `400` when `validFrom` is after `validTo`. On `PATCH`, JSON `null` reopens
a bound. `renameFlights` repoints only the flights dated inside the entry's range. Flights are
matched to the fleet entry whose range covers the flight date, for auto-calculation, reports
and currency alike.

`pageSize` defaults to 20 and accepts up to **500**; a larger value is clamped rather than
rejected, and `pagination.pageSize` echoes the value actually applied. Pages are ordered by
`registration ASC, validFrom ASC` (open-ended first) and bounded in SQL (`LIMIT`/`OFFSET`), so a page costs one bounded query
plus one `COUNT`, not a scan of the whole fleet. Clients that need the complete fleet — the
fleet list, an aircraft picker — must page until `pagination.page` reaches
`pagination.totalPages`; a single request returns at most one page, whatever the fleet size.

### Flights
CRUD on `/flights`, plus `POST /flights/recalculate`
(re-run auto-calculations respecting overrides). Deleting every flight is
`DELETE /users/me/data?scope=flights`; `DELETE /flights/delete-all` is a deprecated alias.
`nightTime`, `crossCountryTime`,
`takeoffsDay`, `takeoffsNight`, `sicTime` and `multiPilotTime` are auto-calculated unless
the request carries them: a number stores that value and sets the matching
`*Override` flag, JSON `null` on `PUT` clears the flag so the server derives the value
again, and an omitted field changes nothing. Every flight response reports the eight
override flags. `aircraftReg` is normalised the same way
as `registration` on create/update. `POST /flights/recalculate` also canonicalises the
user's whole fleet first and reports the outcome as `aircraftNormalized` and
`aircraftConflicts`. Flight responses include the read-only
`departureAirportName` / `arrivalAirportName`, resolved per request from the airport
database and `null` when the stored location does not resolve; they are response-only and
are not accepted on create or update. Flight responses (`GET /flights`, `GET`/`POST`/`PUT
/flights/{id}`) also carry the read-only `displayPicName`: the PIC name the logbook exports
print, resolved by `flightrules.DisplayPICName` — `picName`, else the instructor or a
third-party PIC from the crew, else `"SELF"`; `null` for an FSTD session. The open flight session (`/flight-sessions/current`)
and the analytics `byRoute` rows and flight records carry the same two names. `GET /flights` carries the filter, search, sort and
pagination parameters, plus `updatedSince` for delta sync. Its flights include
`crewMembers` (loaded for the whole page in one query), so a client can show crew in the
list without fetching each flight. The response also carries `totals` — the column sums
(times in minutes, landings, takeoffs, approaches, holds, distance) over **every** flight
matching the filters, not just the page — and `monthTotals`, the same sums per calendar
month for each month that has a flight on the page, so a month heading is complete even
when the month spans two pages. `pagination.total` equals `totals.flights`. `monthTotals` is
only computed for a date-sorted list without `updatedSince` (otherwise it is an empty
array), and `updatedSince` narrows `totals` like any other filter, so a delta-sync
response sums only the changed flights. When the user has an initial-hours snapshot and
the request filters by nothing but a date range reaching back to its cutoff, the response
also carries `logbookTotals` (`totals` with the snapshot added, matching
`GET /users/me/statistics`) and `baseline` (the snapshot's contribution). `totals`,
`monthTotals` and `pagination` stay the logged flights only. See
[FEATURES.md](./FEATURES.md#flight-logging).

`POST /flights` creates either a flight or an FSTD (simulator) session, chosen by
`isSimulator`. Which fields are mandatory depends on the kind, so they are conditionally
rather than unconditionally required and a mismatch is a 400:

| `isSimulator` | Required | Rejected |
| --- | --- | --- |
| absent / `false` | `aircraftReg`, `departureIcao`, `arrivalIcao`, `offBlockTime`, `onBlockTime`, `landings` | `-` |
| `true` | `fstdType`, `simulatedFlightTime` (> 0) | `aircraftReg`, `departureIcao`, `arrivalIcao`, `offBlockTime`, `onBlockTime`, `landings` |

`date` and `aircraftType` are required for both. A session responds with `0` in every
flight-time field and never contributes to statistics, reports, the fleet list or currency
— session time is recorded separately and is never summed with flight time
(EASA AMC1 FCL.050). See [DOMAIN.md](./DOMAIN.md#fstd-simulator-sessions).

Flight responses carry a read-only `isPassenger`. It is `true` when another person is
pilot-in-command and the operation carries no co-pilot seat the user may occupy — the
aircraft is not marked `isMultiPilot`, the user is not listed with the `SafetyPilot` crew
role, and no co-pilot seat was declared. Such a row keeps its route and block times and
responds with `0` in every flight-time field, contributing to no statistic, report or
currency window. Clients never send it; it is derived on save. Sending `sicTime`
explicitly declares the co-pilot seat and is honoured on any aircraft. Mark the aircraft
with `isMultiPilot` (on `POST`/`PATCH /aircraft`) and re-run `POST /flights/recalculate` to
re-derive existing flights. See [DOMAIN.md](./DOMAIN.md#who-may-log-co-pilot-time).

Create and update accept `isPic: true` to declare PIC time on a flight flown while
receiving instruction (14 CFR §61.51(e)(1)(i)). When the crew makes the flight dual
received (a third-party `Instructor` or `Examiner`), the flight responds with `isPic` and
`isDual` both `true` and `picTime` equal to `dualTime`; the shared minutes count once
against `totalTime`. On any other flight PIC is derived from the crew and `isPic` changes
nothing. On `PUT`, omitting `isPic` keeps the stored declaration and `false` removes it.
See [DOMAIN.md](./DOMAIN.md#pic-while-receiving-instruction-faa).

Create and update accept the declared function times `picusTime` (PIC under supervision),
`spicTime` (student PIC), `examinerTime` and `reliefTime`, all integer minutes. They are
never auto-calculated; a declared PICUS/SPIC/relief value carves out of the derived
PIC/SIC/dual time, and the function times together must not exceed `totalTime`
(`examinerTime` overlays and is bounded by `totalTime` alone) — a violation is a 400.
Declaring any of them also declares the crew seat, so a PICUS sector on any aircraft is
never stored as a passenger flight. The four appear on flight responses, in
`GET /users/me/baseline` (`picusMinutes`, `spicMinutes`, `examinerMinutes`,
`reliefMinutes`), in `GET /users/me/statistics` and the per-license statistics, in the
`totals` of `GET /reports/analytics`, as custom-currency metrics
and as logbook query fields. See
[DOMAIN.md](./DOMAIN.md#declared-function-times-picus-spic-examiner-relief).

### Logbook (strict mode and flight history)
Strict logbook mode keeps the history of every flight and classifies late edits as
corrections; see [DOMAIN.md](./DOMAIN.md#strict-logbook-mode-and-the-flight-audit-trail) for the
rules. Nothing below is recorded outside strict mode.

| Operation | Behaviour |
| --- | --- |
| `GET /logbook/mode` | `strict`, `since`, the shortest `draftWindow` (`flight_day` / `hours_48`), `overridesDownwardOnly`, `latestCertifiedThrough`, `voidedCount` (the user's void records, whatever the current mode), the licences that require (`requiredBy`) or suggest (`suggestedBy`) strict mode with their `basis`, and every switch (`events`, oldest first). |
| `PUT /logbook/mode` | `{strict}`. Stores a `manual` event only when the state changes; switching on sets `since`. Switching off is always allowed, also while a licence requires strict mode. |
| `GET /logbook/certifications` | The user's "certified through" statements, newest first. |
| `POST /logbook/certifications` | `{certifiedThrough}` (a date). `201`; `409` `strict_mode_required` when strict mode is off; `422` `certification_in_future` (later than today at UTC+14) or `certification_before_latest`. |
| `GET /flights/{flightId}/revisions` | The flight's revisions, newest first, each with `changes` (field, old value, new value) computed on the server against the next state (the next revision, or the current flight and crew for the newest). Field names are the `Flight` schema's camelCase names; the crew appears as one `crewMembers` change of `{name, role}` arrays. A delete revision has no changes. Owner only (`404` otherwise); works for a deleted flight while a void record exists. |
| `GET /flights/voided` | The user's deleted flights, newest first, with the reason and the flight's last state. |

`PUT /flights/{flightId}` accepts `correctionReason` (max 500 characters). The free-edit window
is anchored on the flight: `hours_48` ends 48 hours after its landing (date plus on-block time in
UTC, rolled to the next day for an overnight flight; the end of the flight day when there is no
on-block time) and `flight_day` at the end of the flight day, so a flight entered after its day
is already a correction. In strict mode an
edit that is a correction without a reason is
`422` with `code: correction_reason_required`, and nothing is written. Under a Swiss licence
`POST /flights` and `PUT /flights/{flightId}` answer `422` with
`code: override_exceeds_calculated` and one `details[].field` per override that exceeds its
calculated value. A completed signature still locks the flight (`409`), and
`DELETE /flights/{flightId}?reason=` (max 500 characters, counted as characters, not bytes) stores the reason on the void
record; a delete is never a `422`.

Signature responses carry `fieldsHash` (SHA-256 of the signed fields, stored when the signature
completed) and `fieldsHashValid` (recomputed on `GET /flights/{id}/signatures[/{sid}]`;
omitted when there is no hash).

The public signing page `GET /sign/{token}` (`getPublicSignatureInfo`) returns `fieldsHash`, the
hash of the flight as shown. `POST /sign/{token}` (`completePublicSignature`) accepts an
optional `fieldsHash`; when it differs from the flight's current hash the answer is `409` with
`code: flight_changed` and no signature is recorded. Without it the request behaves as before.

The bulk deletes (`DELETE /users/me/data`, either scope, and `DELETE /flights/delete-all`)
store a void record per flight in strict mode, flagged `isCorrection` for flights past their
draft window, inside a certified range or that have carried a signature. A `DELETE
/flights/{flightId}` without `reason` stores no reason. `POST /imports/confirm` reports an override above the calculated value under a Swiss
licence as a row error naming the field (`nightTime`, `takeoffsNight`, ...), not as a failed
import.

### Credentials
CRUD on `/credentials` (medicals, language proficiency, clearances, and the German radio
certificates `RADIO_BZF2`/`RADIO_BZF1`/`RADIO_AZF`). `GET /credentials` accepts
`updatedSince`.

### Document files
Reference photos, scans and PDFs attached to a licence or a credential:

| Method | Path |
| --- | --- |
| `GET` | `/licenses/{licenseId}/files`, `/credentials/{credentialId}/files` |
| `POST` | same paths — `multipart/form-data` with a `file` part and an optional `caption` field |
| `GET` | `/licenses/{licenseId}/files/{fileId}`, `/credentials/{credentialId}/files/{fileId}` — raw bytes |
| `DELETE` | same per-file paths |

- **Authenticated like every other endpoint**, downloads included. There is no
  unauthenticated URL, so the bytes cannot be loaded straight into an `<img src>`; fetch
  with the `Authorization` header and render or download the blob.
- **JPEG, PNG and PDF, at most 5 MB and 5 files per document.** The format is decided from
  the file's own bytes — the declared part `Content-Type` is ignored. Oversized files get
  `413`; a document already at its cap gets `409`; anything unrecognised gets `400`.
  - **Images** must have a header that parses as the format they claim, and its declared
    dimensions are capped. Validation stops at the header, because proving every byte
    means a full decode and a full pixel allocation — the cost the dimension cap exists to
    avoid — so a valid header followed by trailing bytes is stored as-is.
  - **PDFs** are checked for the `%PDF-` signature and a `%%EOF` trailer, and nothing more:
    no standard-library parser exists, and adding one for untrusted input would add attack
    surface. That catches truncated downloads and renamed archives, not malicious content.
- **PDFs are always served with `Content-Disposition: attachment`**, images with `inline`.
  A PDF is an active format — scripts, embedded files — and nothing on the server has
  parsed it, so it is never rendered inside the application's own origin. The decision is
  the server's; a client cannot ask for inline. Every response also carries the sniffed
  content type behind the global `X-Content-Type-Options: nosniff`.
- **The whole feature can be switched off** with `DOCUMENT_FILES_ENABLED=false`, in which
  case every one of these endpoints answers `403` — reads as well as writes, since serving
  the blobs is the bandwidth half of the abuse surface the switch exists to close. Stored
  rows are retained and become reachable again if it is switched back on.
  (`DOCUMENT_IMAGES_ENABLED`, the name this shipped under before PDFs, is still honoured.)
- Listings return metadata only (`contentType`, `byteSize`, `width`, `height`, `filename`,
  `caption`); `width`/`height` are null for formats without intrinsic dimensions such as
  PDF. The payload only ever comes back from a single file's own URL.

### Features
`GET /features` — capability probe for optional features an operator can disable, with the
limits a client needs before uploading (`documentFiles.enabled`, `maxBytes`,
`maxPerDocument`, `allowedContentTypes`). Clients should call this once after sign-in and
hide the affected UI rather than discovering the `403` by trying.

### Currency
`GET /currency` (all ratings) and `GET /licenses/{id}/currency`.

Each `ClassRatingCurrency` in `GET /currency` carries `countedClasses` when flights on more
than the rating's own class count toward it (EASA LAPL(A) and SEP(land)+TMG pooling, and the
FAA airplane class pools that join piston, turboprop and jet aircraft of one engine count and
surface — see [DOMAIN.md](./DOMAIN.md#credited-classes)); the field is absent otherwise. Its
items are aircraft classes, so they may include `MET_LAND`, `MET_SEA`, `SEJ_LAND` and
`MEJ_LAND`, which are not class rating types. It carries
`creditedUltralightKinds` when ultralight flights count too: `THREE_AXIS` /
`THREE_AXIS_MOTORGLIDER` toward EASA SEP/TMG and LAPL(A) time and landings (FCL.035(a)(4)), or
the kinds a German `ULTRALIGHT` rating covers. A German ultralight passenger currency entry
carries `ulKind`, one entry per kind (see [DOMAIN.md](./DOMAIN.md#ultralights)). GYROPLANE
ratings follow FCL.240.G, and an SPL TMG rating may carry `rating.sfcl_tmg_exempt`; see
[CURRENCY_MESSAGES.md](./CURRENCY_MESSAGES.md).

### Custom Currency
User-authored currency rules under `/custom-currency` — a rule is a declarative document (a
rolling `window`, optional `filters` selecting which flights count, and `requirements`
measured against aggregated flight metrics, all combined with AND) evaluated against the
user's flights by the same engine that runs the regulatory rules.

- `GET`/`POST /custom-currency` — list (each rule bundled with its current evaluation) and
  create. An account holds at most 200 rules.
- `GET`/`PUT`/`DELETE /custom-currency/{ruleId}` — read, replace, remove.
- `POST /custom-currency/preview` — evaluate an unsaved definition while it is being written.
  Under the `expensive` rate limit.
- `PUT /custom-currency/{ruleId}/enabled` — pause or resume. A paused rule is kept and listed
  but not evaluated and not surfaced as active currency.
- `PUT /custom-currency/{ruleId}/notify` — per-rule opt-in to expiry/lapse emails. Mail is
  only sent when the rule is enabled and the user has email notifications on.
- `POST`/`DELETE /custom-currency/{ruleId}/share` — enable or disable sharing. Enabling mints
  a share token (stable across disable/enable cycles).
- `GET /custom-currency/shared/{shareToken}` — the read-only projection of a shared rule,
  owner identity omitted. `POST /custom-currency/shared/{shareToken}/import` copies it into
  the caller's account, recording provenance in `importedFrom`.

Rules are stored server-side per user (`custom_currency_rules`), so they are available on
every device the pilot signs in on, and they travel in the JSON export.

### Maps & Reports
Airport lookup/search, route and airport statistics, trends, and stats-by-class, plus
the downloadable airport pack:

- `GET /airports/{icaoCode}` — one airport by identifier: the ICAO code, or the
  OurAirports local identifier (e.g. `DE-0249`) for a field without one.
- `GET /airports/search?q=` — identifier-prefix matches first, in identifier order, then
  local-code prefix matches (`LF07` → `LF0723`), then airports with a name word starting
  with `q` (case- and diacritic-insensitive), up to `limit`. Each airport carries its
  `localCode` when it has one, for autocomplete display.

- `GET /airports/pack` — the complete merged airport database as a gzip-compressed JSON
  envelope `{etag, generatedAt, count, airports}` with `airports` sorted by ICAO code,
  for clients that need offline nearest-airport matching (the iOS Share Extension).
- `GET /airports/pack/status` — the pack's `etag`, `generatedAt`, `count` and
  `sizeBytes` without the body. The `etag` is a hash over the airport data alone, so it
  survives refreshes that produce identical data; clients re-download only on a changed
  `etag`. Both endpoints answer **503** while the airport database has never loaded.

Also
`GET /reports/analytics` — the whole Reports page in one round trip (totals, monthly and
yearly series, breakdowns, patterns, records), scoped by `months` (0 = all time). Its
`totals` include the user's initial-hours snapshot whenever the timeframe reaches back to
the snapshot's cutoff date, so they agree with `GET /users/me/statistics`; the contribution
is reported separately as `baseline`. Per-month, per-aircraft and per-airport breakdowns
cover logged flights only — there is nothing to attribute a snapshot to.
`limit` caps the ranked lists only: `byCountry`, `totals.distinctAirports`,
`totals.distinctCountries` and the airport records (`homeBase`, `farthestAirport`) are
computed from every visited airport, not just the returned `byAirport` rows.
`records.homeBase` is the user's `homeAirport` when set (`homeBaseSource: "setting"`) —
whether or not it was flown to in the timeframe — and otherwise the most-visited airport
(`homeBaseSource: "mostVisited"`); `homeBaseName` carries its name, and
`farthestAirport` is measured from it — or from the most-visited airport when the home base
has no known position.
`byInstructor` covers the flight's instructor name plus every `Instructor` or `Examiner`
crew entry that is not the logbook owner, one row per person (folded like `byCrew`), each
flight counted once per instructor. `byCrew` leaves out entries naming the owner, matched
as `flightrules.MatchesUser` matches the profile name.
In both, a person with a contact is named as the contact is, so a merged person shows one
name even where signed flights keep an older spelling; anyone else shows as last logged.
`totals.crossCountryPicMinutes` sums, per flight, the smaller of PIC and cross-country
time; the snapshot has no such split, so it covers logged flights only too.

### Custom Reports
User-defined flight reports under `/reports/custom` — a flight filter (`CustomReportFilter`,
the same semantics as the matching `GET /flights` query parameters) plus a `groupBy`
dimension and one `metric`, saved and re-run on demand. An account holds at most 100.

- `GET`/`POST /reports/custom` — list, in display order (`position`, then creation time),
  and create.
- `POST /reports/custom/preview` — evaluate an unsaved definition while it is being built.
  Under the `expensive` rate limit.
- `PUT /reports/custom/order` — set display order; `reportIds` must list every owned report
  exactly once.
- `GET`/`PUT`/`DELETE /reports/custom/{reportId}` — read, replace (position is kept), remove.
- `GET /reports/custom/{reportId}/result` — evaluate a saved report.
- `GET /reports/custom/{reportId}/export?format=csv|pdf` — download one report on its own:
  CSV carries one row per group plus a totals row; PDF adds a filter summary and a bar chart
  of the report's metric. Under the `expensive` rate limit.

`groupBy` is either a time dimension (`month`, `year`, `dayOfWeek`) — chronological,
gap-filled across the window, and always covering all 7 weekdays for `dayOfWeek` — or a
ranked dimension (`aircraftType`, `registration`, `departure`, `arrival`, `route`) — sorted
by the report's `metric` descending, then by key, and capped at `limit` (default 20, max
100; groups left out are reported as `otherGroups` but still counted in `totals`). The
`window.kind` values are `all`, `lastMonths` (the current calendar month plus `months - 1`
before it), `yearToDate` and `range`; relative windows are resolved in UTC on every run, so
`startDate`/`endDate` in the result can shift between calls to the same saved report.

Every row and the `totals` carry every metric regardless of the report's chosen one;
`value` just repeats that metric for charting. Duration metrics count only flights that are
flight time — FSTD sessions and passenger flights are excluded, the same rule as elsewhere
(see [DOMAIN.md](./DOMAIN.md#fstd-simulator-sessions)) — except `fstdTime`, which sums FSTD
session time separately.

Reports are stored server-side per user (`custom_reports`), so they travel in the JSON
export; a licence-scoped report is re-pointed at the restored licence or loses the scope
if the backup does not carry it.

### Contacts
CRUD and search on `/contacts` (reusable crew/instructor records). `GET /contacts`
accepts `updatedSince`.

Contacts are keyed by name — unique per user, case-insensitive, whitespace-trimmed — and
are created automatically for every crew name written by `POST`/`PUT /flights`, import
confirm and backup restore. So:

- `POST /contacts` returns **409** if the user already has that name. It is for adding
  email/phone to somebody the logbook already knows, not for a second row.
- `PUT /contacts/{id}` renaming a contact rewrites the crew entries of the user's
  **unsigned** flights to match, and reports how many in `X-Crew-Entries-Renamed`
  (listed in the CORS `ExposeHeaders`, without which a browser client cannot read it).
  Flights with a completed instructor signature keep the name they were signed with.
  Renaming onto an existing name returns **409** — contacts are never merged implicitly.
- `POST /contacts/{id}/merge` with `{ "sourceIds": [...] }` (1 to 50) merges other contacts
  into this one, in one transaction, and returns the merged contact with the counts
  (`contactsMerged`, `crewEntriesUpdated`, `picNamesUpdated`, `instructorNamesUpdated`, `flightsUpdated`,
  `signedFlightsSkipped`).
  - The target keeps its id, its name and every non-blank field; blank email, phone and
    notes are filled from the sources in the order given.
  - Crew entries and a stored `picName` on unsigned flights take the target's name.
  - Signed flights keep their crew, PIC and instructor names; only the `contactId` of the crew
    entry moves. `updatedAt` moves on every affected flight, signed or not, so delta sync
    delivers the new link, and the sources appear in `GET /sync/deletions`.
  - `rewriteInstructorNames: true` also rewrites a matching free-text `instructorName` on
    unsigned flights.
  - `dryRun: true` stores nothing and returns what the merge would do, for a confirmation
    screen.
  - Merging a contact into itself, or an empty or oversized list, is **400**. An id that is
    unknown or belongs to another user is **404**, and nothing is merged.
- `GET /contacts/merge-suggestions` returns up to 500 pairs that look like the same person
  (`target`, `source`, `reason`), the most certain first. It only suggests: a client lets the
  pilot confirm each pair through the merge endpoint and then asks again. Dismissed pairs are
  not stored.
- `DELETE /contacts/{id}` removes only the address-book entry. Crew entries keep their
  name and have `contactId` set to null, so the logbook is unchanged and the delete is
  allowed even for contacts on signed flights.

### Import / Export
CSV/XLSX/JSON import (upload → preview → confirm, plus direct JSON import and import
history) and export to CSV, JSON, PDF, and vCard.

CSV mapping rules — the stored day/night landing and takeoff split, SIC and multi-pilot
columns read from template-known columns, and override flags — are in
[FEATURES.md](FEATURES.md) under the import templates. The preview carries the mapped
`sicTime`, `multiPilotTime`, `takeoffsDay` and `takeoffsNight`; a confirm whose flight was
created but whose crew could not be saved reports a `crewMembers` row error and the status
`partial`.

`ImportColumnMapping.durationFormat` (`auto` default, `decimal`, `minutes`) sets how a bare
number in a duration column is read; `decimal` reads `2` as 120 minutes. `auto` reads a
column as `decimal` when its cells are all bare numbers and at least one has a fraction.
`POST /imports/upload` suggests `decimal` for such columns, and the preview's flights carry
the converted minutes.

`ImportField` also has five aircraft targets — `aircraftClass`, `aircraftIsComplex`,
`aircraftIsHighPerformance`, `aircraftIsMultiPilot`, `aircraftIsTailwheel`. They never
change a flight; `POST /imports/confirm` applies them to each aircraft it creates for a
registration not yet in the fleet (counted in `aircraftCreated`) and leaves existing
aircraft unchanged.

`ImportField` has two simulator targets, `simulatedFlightTime` and `fstdType`. A row with
positive simulator time imports as an FSTD session and needs no registration, airports or
flight time; a row whose flight time differs from its simulator time is a row error. Upload
never suggests them.

### My data: `/users/me/data`

One resource holds every operation on a pilot's own data. Tag `Users`, bearer auth.

| Method | `operationId` | What it does |
| --- | --- | --- |
| `GET /users/me/data` | `exportUserData` | The full-fidelity JSON backup, as an attachment (`Content-Disposition: attachment; filename=ninerlog_backup_<date>.json`). Body schema `BackupPayload`. |
| `POST /users/me/data` | `restoreUserData` | Restores a backup. Query `mode=restore` (default) or `mode=replace`. Body `BackupPayload`, response `ImportJSONResult`. |
| `DELETE /users/me/data` | `deleteAllUserData` | Wipes data and keeps the account. Query `scope=all` (default) or `scope=flights`. |

`GET /exports/json`, `POST /imports/json` and `DELETE /flights/delete-all` remain as
**deprecated aliases** (`deprecated: true` in the spec). They are served by the same code,
with the same modes, status codes, limits and time budget; `DELETE /flights/delete-all` keeps
its `{deleted}` response. The frontend moves to the new routes in its own PR; the iOS app
still calls the old ones, so they are not removed.

**Backup content.** Flights (with crew), aircraft, licences with class ratings and privileges, credentials,
contacts, custom currency rules, custom reports, notification preferences, the
carried-forward hours baseline, and the strict logbook mode with its flight revisions, mode
switches and logbook certifications (`logbookMode`, `flightRevisions`,
`logbookCertifications`). It is the same payload a cloud backup run writes
(`cloudbackup.Payload` is the single definition of both; `BackupPayload` in the spec mirrors
it, and `payload_spec_test.go` fails when they drift). Binary document files and instructor
signatures are not part of it.

**Restore modes.** A restore is all-or-nothing: the whole restore, and the wipe of `replace`,
run in one database transaction, so a failure writes nothing.

- `restore` needs an empty account. *Non-empty* means at least one flight, aircraft, licence,
  credential, contact, custom currency rule or custom report; notification preferences and
  the flight baseline are single-row settings and do not count. A non-empty account answers
  `409` with `code: account_not_empty` and nothing is written, so restoring the same backup
  twice cannot double the logbook.
- `replace` deletes those collections plus flight crew and import history, then restores,
  in the same transaction. While the account holds licence or credential document files or
  signed flights, which a backup does not carry, it answers `409` with
  `code: replace_would_drop_attachments` and nothing is written.
- Notification preferences and the flight baseline are overwritten by a backup that carries
  them, in both modes. A flight keeps its ID when no flight, no other user's history and no
  void record of the account holds it, and gets a new one otherwise (its crew follows); every
  other ID is regenerated. A custom currency rule's sharing state is never carried over; a custom report scoped to a licence is re-pointed at that licence's
  restored copy, or loses the scope if the backup does not carry it.
- Restoring does not go through the per-account limit on custom currency rules or reports,
  and a rule or report whose definition fails today's validation is still restored: rules
  come back with `enabled` and `notify` false, and every such row is listed in the
  `warnings` array of the result as `{section, index, message}` (at most 1000 are listed). A
  row the database cannot store, such as an unknown crew role or an over-long name, fails the
  restore with `400` naming the section and position.
- The logbook history is restored in the same transaction. Revisions follow their flights to
  the restored ids (a deleted flight's void records keep its id, or share one fresh id when
  something else holds it), keep their revision number, kind, source, reason, correction flag
  and time, and lose crew contact links; a revision whose number the account already holds is
  skipped. Mode switches and certifications keep their timestamps; a restored flight keeps its
  `createdAt` (the flight date at 00:00 UTC when the backup has none), never later than the
  time of the restore. A strict backup switches a
  non-strict account to strict mode with an `import` event. A revision whose snapshot is not
  a JSON object with a valid `id` and `YYYY-MM-DD` `date` (or whose crew snapshot is
  malformed), an unknown kind or trigger, a certification with an unreadable date, or a
  revision without `changedAt`, a mode event without `createdAt` or a certification without
  `certifiedAt` fails the restore with `400`. The result reports `flightRevisionsImported` and
  `logbookCertificationsImported`.
- In a strict account `replace` keeps the history: the wipe runs with change source `import`
  and reason "Replaced by backup restore". A flight that comes back under its own ID is
  unchanged by the wipe and gets no void record; every other deleted flight gets one, flagged
  as a correction when deleting it would be one. Existing revisions, mode switches and
  certifications stay; the backup's are added, so replacing an account with its own backup
  twice adds nothing.
- Errors never carry internal text. Unreadable JSON, a wrong `format` and invalid entries are
  `400`; a body over the limit is `413`; an unsupported version is `422`.

**Versions.** `version` is `<major>.<minor>`; every release so far writes `1.0`
(`cloudbackup.PayloadVersion`). A backup without a `version`, or with any `1.x`, is accepted;
a newer major version answers `422` with `code: backup_version_unsupported`. Unknown fields
are ignored, so an additive change needs no new major version. Every released version keeps
a fictional backup in `internal/service/cloudbackup/testdata/backup-v<version>.json`, and a
test restores each of them: a payload change that breaks one is a breaking change.

**Limits and time.** The body may be up to 200 MiB and hold up to 100,000 flights and
100,000 contacts (2,000 of each other section). Export and restore run with a 5-minute
request budget instead of the usual 15 seconds: the request-timeout middleware has a
per-path override, the handler lifts the server's read and write deadlines for the request,
and the restore transaction sets `statement_timeout` to 4 minutes. `GET` and `POST` share the
`expensive` rate-limit bucket (15 per minute per user); `DELETE` stays on the general limiter.
Flights and crew are written with multi-row `INSERT`s of at most 500 and 1,000 rows.

**Delete scopes.** `scope=all` removes flights, aircraft, licences, class ratings, licence privileges, contacts,
credentials, import history, Quick Log sessions and notification logs; it does not remove
custom currency rules or custom reports. `scope=flights` removes flights, their crew and
the import history, and reports the count as `deletedFlights`. Each runs in one transaction.

`GET /exports/csv` writes flights in the standard (ForeFlight-compatible), EASA, FAA or
vsimakhin/web-logbook column layout (`format`). Without filters it exports the whole logbook in
chronological order. It also accepts every `GET /flights` filter — `q`, `search`, `startDate`,
`endDate`, `aircraftReg`, `departureIcao`, `arrivalIcao`, `isPic`, `isDual`,
`logbookLicenseId` — and `sortBy`/`sortOrder`, and exports *every* matching flight: there is no
pagination. An invalid `q` returns 400. `totals=true` appends one totals row after the last
flight: `Total (N flights)` in the first column and the sum of every time, count and distance
column in that layout's format. A file with a totals row is a report, not an import source.

In strict logbook mode the standard, EASA and FAA layouts end in two more columns:
`corrected` (`true` or `false`, like the other boolean columns) and `last_corrected_at` (the
latest correction: its UTC date in the user's `dateFormat`, then the time as `HH:MM`; empty
when the flight has none); the totals row is padded to match. A standard-mode
user gets the unchanged layout, byte for byte. The web-logbook layout never carries them.

`GET /exports/vcard` returns the address book as a vCard 3.0 `.vcf` attachment: name,
email, phone, notes, the contact's logged crew roles as `CATEGORIES`, and a stable `UID`
so a re-import updates existing cards instead of duplicating them.

`GET /exports/pdf` renders the logbook as a print-ready PDF:

- `format` — `easa` (AMC1 FCL.050 columns, times in h:mm), `faa`
  (14 CFR § 61.51 / ASA-Jeppesen columns, decimal hours), or `summary`
  (grand totals only). Default `easa`.
- `layout` — `spread` (default) is a book-style two-page spread (left + right
  facing pages) for double-sided printing; intentionally-blank filler pages
  (one at the start, one before the totals summary) keep each spread on facing
  pages when printed duplex. `single` condenses all columns onto one landscape
  page per batch of flights, designed for single-page A4 landscape printing.
  Ignored for `summary`.
- `page_size` — `a4` (default), `a5`, or `letter`; always landscape.
- `rows_per_page` — optional flight-row count per logbook page (5–60). Row
  height — and, for dense layouts, the body font — scales dynamically to fill
  the page: fewer rows print larger and airier, more rows denser. Clamped to
  what stays legible on the chosen page size; ignored for `summary`.
- `logbookLicenseId` — restrict flights to the aircraft classes of one licence.

**Strict logbook mode adds the audit trail** to the `easa` and `faa` formats (both layouts);
a standard-mode user's PDF is unchanged and `summary` never carries it:

- the remarks of every flight with at least one correction revision end in `†n`, where `n`
  is the 1-based index into the appendix's `REF` column. The marker is kept when the
  remarks are truncated to the column and next to an instructor endorsement block;
- after the totals summary, an appendix: *Logbook History* (`History recorded since <date>`
  and every mode switch with its date, on/off and trigger), *Change Log* (every `update`
  revision, one row per changed field: revision time, flight date, registration, route,
  field, old -> new, reason, correction yes/no, and the source, with recalculation,
  aircraft re-registration and import labelled `System: ...`), *Voided Entries*
  (deleted-at, flight date, registration, route, total, reason) and, when any signed
  entry carries a fields hash, *Signature Hashes*;
- the first 12 hex characters of `fieldsHash` print after the credential and date in each
  endorsement block (and in *Signature Hashes*, which survives a block too narrow for it);
- every page footer carries `History recorded since <date>`.

Labels in the PDF are English, like the rest of the PDF.

**Every logged row is printed**, co-pilot (SIC) flights included. Co-pilot time
is part of total time of flight, and the EASA layout has a CO-PILOT column for it
(AMC1 FCL.050 col 16), so the sheets and the totals summary both cover the whole
logbook.

**Instructor sign-offs print with the flight they attest.** A flight locked by a
completed `FlightSignature` renders an endorsement block in the right-hand part of
its REMARKS AND ENDORSEMENTS cell: the instructor's captured ink, their name, and
`No. <credential> · <signed date>`, on a tinted panel with a gold edge marker; the
remark text keeps the space to its left. The block adapts to the column it is in —
a narrow layout drops the credential line, then abbreviates the given names
("Katrin Vogelsang" → "K. Vogelsang"), and where ink and name cannot both fit the
name wins, because an unattributed mark tells an inspector nothing. Voiding a
signature unlocks the flight and removes the block from the next export. The ink is
re-encoded down to print resolution and embedded once per signature; a raster that
cannot be decoded, or that exceeds the per-document embedding budget, costs the
image and not the signer's details. The `summary` format has no flight rows and so
carries no endorsements.

Every logbook page carries the three-row totals block (TOTAL THIS PAGE /
TOTAL FROM PREVIOUS PAGES / TOTAL TIME) and a certification + signature strip
("I certify that the entries in this log are true[.and correct.]" with
PILOT'S SIGNATURE and DATE rules), so each printed page — or the right-hand
page of each spread — can be individually signed. Exports are capped at
10 000 flights per PDF.

A flight the pilot was **carried on as a passenger** (`isPassenger`) logs no flight
time, and is left out of every PDF format: it would print an empty logbook row and
contribute nothing to any total, including the summary page's flight count. An
**FSTD session** (`isSimulator`) likewise carries no total time, but still prints —
its session time belongs in the FSTD columns. CSV and JSON exports carry both.

**Prior experience opens the balance.** If the pilot has recorded an
initial-hours snapshot (`PUT /users/me/baseline`), those hours are carried
into the first TOTAL FROM PREVIOUS PAGES row and into every running total,
the TOTAL TIME rows and the summary page after it — the way a paper logbook
carries the previous book's closing totals forward. Without it the TOTAL TIME
row of a pilot who joined mid-career would understate their real total time.

A snapshot records fewer figures than a logbook sheet has columns: it holds no
single-/multi-engine split, no FSTD session time, no FAA actual-vs-simulated
instrument split and no approach or hold counts, so those columns count logged
flights only rather than being given an invented breakdown. Both facts are
disclosed on the document itself — a footer line on every page ("Totals include
*h:mm* brought forward (as of *date*)") and a note under the summary table.

A `logbookLicenseId`-filtered export covers only part of the logbook, so the
career-wide snapshot is deliberately left out of it.

### Legal
`GET /legal`, `GET /legal/{documentType}` and `GET /legal/{documentType}/changes` are public;
`GET/POST /users/me/legal` reads and records the caller's acceptance. When the operator
publishes documents, `POST /auth/register` needs `acceptedDocuments`, and authenticated
requests of accounts that have not accepted the current versions answer `403` with
`code: legal_acceptance_required`, except for signing in and out, export and deletion. See
[LEGAL_DOCUMENTS.md](./LEGAL_DOCUMENTS.md).

### Admin
User management (list, disable/enable, unlock, reset 2FA, delete), platform stats,
audit log, config, maintenance (token cleanup, SMTP test, trigger notifications,
unverified-account sweep), email deliverability, and announcements. `GET /admin/stats` also
counts `strictLogbookUsers`, `flightRevisions`, `flightCorrections`, `voidedFlights` and
`logbookCertifications` (counts only, never contents).

Email deliverability: `GET /admin/email/deliveries` is the per-send log of what SMTP
said, `GET /admin/email/suppressions` lists addresses that refused mail permanently,
and `DELETE /admin/email/suppressions/{email}` lifts one. See
[AUTHENTICATION.md](./AUTHENTICATION.md#email-deliverability) for what each delivery
status means and what it does not claim.

Update availability: `GET /admin/update` answers from a cache the background release
check fills, so it never blocks on GitHub. Each component reports `up_to_date`,
`update_available` or `unknown`, and `updateAvailable` is true when any of them is
behind. The API's own version and commit come from its build stamps; the frontend
passes its own as `?frontendVersion=` and `?frontendCommit=`, since only the browser
knows which frontend image is serving.

`channel` says which comparison produced the state:

- `release` — the build carries a semantic version, compared against the newest
  published release of its repository. This is what a deployment pinned to `:v1.3.4`
  gets.
- `commit` — the build carries only a commit, which is what the `:latest` tags are.
  It is compared against the head of `UPDATE_CHECK_BRANCH` (default `main`), and
  `behindBy` reports how many commits it is behind, with `compareUrl` linking the
  diff. A build that has diverged from the branch — a fork, or a locally built
  image — reports `unknown` rather than guessing.

`unknown` therefore means neither comparison was possible: no semantic version, no
commit, or nothing looked up yet. A commit reported for the first time is `unknown`
until the comparison lands, a moment later. Deployments that set
`UPDATE_CHECK_ENABLED=false` make no outbound request and report
`checkEnabled: false`.

### Backups
List providers, manage destinations (CRUD), test/run a destination, and inspect run
history. See [FEATURES.md](./FEATURES.md#cloud-backups).

### Sync
`GET /sync/deletions` — deletions since a watermark, for offline-capable clients. See
[Deletions](#deletions-get-syncdeletions).

### Public
`GET /announcements`.

## Conventions

- JSON field names are `camelCase`.
- Resource ownership is enforced in services: a user can only read/modify their own data;
  violations return 403.
- Pagination is used on list endpoints that can grow large (e.g. flights); see the spec
  for parameter names.
- The list endpoints for flights, aircraft, contacts, credentials and licenses accept
  `updatedSince` for incremental sync — see [Delta sync](#delta-sync-updatedsince) — and
  their deletions are reported by [`GET /sync/deletions`](#deletions-get-syncdeletions).

> When you add or change an endpoint, update `api-spec/openapi.yaml` first, regenerate,
> implement the handler/service, add tests, and update this document and
> [FEATURES.md](./FEATURES.md) if the feature surface changed.

## Flight time source (frontend issue #483)

`User.defaultFlightTimeMethod` and `PATCH /users/me.defaultFlightTimeMethod` accept `block`
(default), `hobbs`, or `manual`. The preference applies when creating a flight without an explicit method or block timestamps.
Older clients that send block timestamps and omit `flightTimeMethod` continue to create block
flights. The preference never changes existing flights, and FSTD creation defaults to block.

Flight responses, creates, updates and backup flights carry `flightTimeMethod`,
`hobbsStartTenths` and `hobbsEndTenths`. Meter readings are integers in tenths of an hour:
15234 represents 1523.4 hours. Readings range from 0 to 99999999; both are required when
calculating a Hobbs duration, and the end must exceed the start. Invalid methods or readings return 400.
Create totals are calculated by the server. Hobbs total minutes equal `(end - start) * 6`.
Block timestamps remain optional on Hobbs flights and never replace the meter-based total.

Updates retain an omitted method and omitted readings. Switching to block requires a complete
pair of block timestamps unless an explicit total is retained. Meter observations remain in the
record unless explicitly cleared with JSON null. Editing unrelated fields preserves recorded totals.
Simulator entries reject Hobbs methods/readings; passenger entries retain the readings but log
zero flight time, following the existing passenger rules. Converting a Hobbs or Entered flight,
or one with an entered total, to an FSTD session (`isSimulator: true`) returns 400 unless the
same request sends `flightTimeMethod: "block"` and null `hobbsStartTenths`, `hobbsEndTenths` and
`manualTotalTime`; the message names those fields, and nothing is cleared implicitly.

`PUT /flights/{id}` and `totalTime`:

- A block flight without an entered total keeps the legacy rules: a complete pair of new block
  times recomputes `totalTime` and wins over a `totalTime` in the same request; otherwise
  `totalTime` is stored as sent.
- On a Hobbs or Entered flight, a flight with an entered total, or a request that changes
  `flightTimeMethod`, a `totalTime` equal to the stored total, the stored source minutes or the
  minutes the updated source resolves to is an echo and changes nothing. Any other value is
  the pilot setting the total: it is stored as `manualTotalTime`, so it stays authoritative,
  and the method and Hobbs readings are kept.
- Block times sent for such a flight are stored; they recompute the total only on a block flight
  without an entered total.
- A request that changes `manualTotalTime` and sends a `totalTime` that is not an echo and
  differs from the resolved total returns 400. Echoing the stored pair, including a passenger
  flight's stored `totalTime` of 0 with its `manualTotalTime`, succeeds.
- A Hobbs or entered duration over 24 hours (1440 minutes) returns 400; legacy block totals are
  not bounded.

Clearing `offBlockTime`, `onBlockTime`, `departureTime` or `arrivalTime` on a Hobbs, Entered or
entered-total flight takes an optional `clockTimePolicy`: `preserve` freezes the night time and
take-off/landing splits as overrides, `recalculate` resets the automatic night time. Without a
policy the clocks are cleared and the regular auto-calculation runs, as for any older client;
the policy is required (400) only when the request also sends `flightTimeMethod`,
`manualTotalTime`, `hobbsStartTenths` or `hobbsEndTenths`. A signed flight answers 409 before
any of these validations.

Times of day on create and update accept `HH:MM` or `HH:MM:SS`; fractional seconds and a zone
suffix (`Z`, `+02`, `+02:00`) are dropped. Departure and arrival times are otherwise stored as
sent; invalid block times return 400 `Invalid block times format`. Flight time errors carry
fixed messages.

CSV import adds the target fields `flightTimeMethod`, `hobbsStart`, `hobbsEnd`,
`manualTotalTime`, `picTime`, `dualTime`, `picTimeOverride` and `dualTimeOverride`. Only the
NinerLog Standard CSV template suggests them, and only for its own export headers
(`FlightTimeMethod`, `HobbsStart`, `HobbsEnd`, `ManualTotalTime`, `PICEntered`, `DualEntered`,
`PICTimeOverride`, `DualTimeOverride`). Every other template suggests exactly what it did
before these fields existed: ForeFlight's `HobbsStart`/`HobbsEnd` stay ignored, and headers
such as `PIC Time`, `Dual Time` or `Dual Received` keep their previous suggestion (the
`isPic`/`isDual` crew-role fields, or unmapped). An existing file therefore imports as Block
with the same totals and calculated credits as before. A pilot opts in by mapping a column to
one of the new fields by hand on the mapping screen.

Row rules for the new fields:

- Meter readings are decimal hours with at most one decimal place (dot or comma), independent
  of the duration format. A mapped reading makes the row Hobbs unless a method column is
  mapped; a Hobbs row needs both readings, and the end must exceed the start.
- A mapped entered total (`manualTotalTime`) makes the row Entered unless a method is mapped.
- A Hobbs difference or entered total above 24:00 on one row is a row error. The legacy
  `totalTime` column of a Block row is not bounded.
- `picTime` / `dualTime`: an empty cell is not set, and the credit is derived from the crew as
  usual. Any duration, including `0` or `0:00`, is an explicit credit stored with its override
  flag. A mapped `picTimeOverride` / `dualTimeOverride` cell of `false` drops the credit.
  A credit above the row's total is a row error. When both credits are positive and together
  exceed the total (a paper logbook with PIC 1.5 and dual 1.5 in 1.5 h), the row is declared
  PIC-while-dual, as with a mapped `isPic` column; a PIC/dual split within the total stays
  undeclared. Auto-calculation keeps an explicit PIC-while-dual declaration with an entered dual
  credit even without an instructor in the crew.
- Rows without a method, reading or entered total import as Block, independent of the user's
  default method.
- A mapped total that conflicts with the calculated source uses the calculated total by
  default. Set `totalTimePolicy` to `review` to reject a conflicting row or `recorded` to keep
  that row's recorded total (also bounded at 24:00).

The Entered source (API enum `manual`) requires a positive `manualTotalTime` in whole
minutes. Block and Hobbs entries may use the same field to keep a recorded total without
discarding their optional clocks or meter readings. The recorded total survives edits and
recalculation until explicitly removed. An older client's `totalTime` echo does not change
an existing recorded duration; a changed `totalTime` sets it, as described above. Strict mode
treats `manualTotalTime` as an override: entering or raising it after the flight day is a
correction, and under a downward-only licence it must not exceed the source minutes.

`overridePicTime` and `overrideDualTime` on create or update are optional independent minute credits.
Echoed `picTime` and `dualTime` response fields do not change these credits.
JSON null restores crew derivation, omission preserves the existing setting, and zero is an explicit
zero. `picTimeOverride` / `dualTimeOverride` describe their state in responses/backups. Each credit
must fit within the flight duration, and positive PIC and dual credits together must fit within it
unless the flight is declared PIC while dual (`isPic` with a dual-received crew or a positive `overrideDualTime`); otherwise `400`. Other function columns still
share the remaining duration. Strict downward-only policies still apply. Crew-role booleans retain the existing PIC-while-dual declaration; minute overrides are independent.

Standard CSV adds `ManualTotalTime`, `PICEntered` and `DualEntered` columns and the
`PICTimeOverride` / `DualTimeOverride` flags. The three durations are always exact `H:MM`,
whatever the decimal separator preference, so a reimport restores the entered minutes exactly;
every other duration column, `TotalTime` included, stays in one-decimal hours. `ManualTotalTime`
is blank without an entered total, and `PICEntered` / `DualEntered` are blank unless the
matching override is set. Map these to `manualTotalTime`, `picTime`, `dualTime`,
`picTimeOverride`, `dualTimeOverride`.

### Acceptance scenarios

- C1 (Tom, FAA instrument pilot): log a Hobbs flight or enter recorded duration and independent
  training credits; the method and exact minutes survive edits and recalculation.
- C4 (Heinz, migrating pilot): import exact recorded credits from a CSV by mapping the columns,
  without inventing clock observations. A ForeFlight export imports as Block with its Hobbs
  columns ignored, exactly as before.
- G1/G2/G3: legacy clients and new block-default accounts continue to enter block flights.
  Echoing computed response values does not opt in to a new credit override.
