# Data Model

This document describes the domain entities, their relationships, and the database
schema strategy. The Go domain structs live in `internal/models`; the persisted schema
is defined by the ordered migrations in `db/migrations`.

## Entity relationship overview

Every user-owned entity is scoped by `user_id` and cascades on user deletion. Flights are
intentionally **not** linked to a specific license (they were detached in migration
`000018`) — currency is computed per class rating by aggregating all of a user's flights.

```mermaid
flowchart TD
    User((User))
    User --> License
    User --> Aircraft
    User --> Credential
    User --> Contact
    User --> Flight
    User --> FlightBaseline
    License --> ClassRating
    Flight --> FlightCrewMember

    subgraph auth["Auth / session side tables (owned by User)"]
        direction LR
        RefreshToken
        PasswordResetToken
        EmailVerificationToken
        WebAuthnCredential
        WebAuthnSession
        NotificationPreference
        NotificationLog
        BackupDestination --> BackupRun
    end

    subgraph platform["Platform-wide tables"]
        direction LR
        AdminAuditLog
        SystemAnnouncement
    end

    User -.-> auth
```

## Core entities

### User (`internal/models/user.go`, migrations 1, 11, 26, 28, 34, 35, 40, 45, 50, 74, 78, 79, 85, 86)

The account holder. Notable fields:

- Identity: `Email`, `PasswordHash` (bcrypt; never serialized), `Name`.
- Verification & security: `EmailVerified`, `TwoFactorEnabled`, `TwoFactorSecret`,
  `RecoveryCodes`, `FailedLoginAttempts`, `LockedUntil`, `Disabled`, `LastLoginAt`.
  `users.reauth_failed_attempts` and `users.reauth_locked_until` (migration 86) exist only in
  the database; see [AUTHENTICATION.md](AUTHENTICATION.md#password-confirmation-lockout).
  `LastLoginAt` is written by every path that issues a session — password login,
  the 2FA second factor, passkeys and OIDC — but not by a token refresh or the
  verification link, which starts no session. See
  [AUTHENTICATION.md](AUTHENTICATION.md#login).
  `TwoFactorSecret` (`users.two_factor_secret`, `TEXT` since migration 85) holds the TOTP
  seed as an `enc:v1:` AES-256-GCM blob under `TOTP_ENCRYPTION_KEY`, or as legacy base32
  plaintext until the startup pass encrypts it. See
  [AUTHENTICATION.md](AUTHENTICATION.md#secret-storage).
- Admin: `IsAdmin` (`users.is_admin`, migration 78; never serialized) — the per-account
  admin flag, partial index `idx_users_is_admin`. Written only by the admin-role
  repository methods, never by `Update`, and not part of the export. See
  [AUTHENTICATION.md](AUTHENTICATION.md#admin-access).
- Activity: `users.last_active_at` (migration 74; not on the Go model) is the last
  authenticated API request, written by the `RecordActivity` middleware at most once
  per five minutes per account and by every login. Exposed only as `lastActiveAt` in
  the admin user list. See [AUTHENTICATION.md](AUTHENTICATION.md#last-active).
- Strict logbook mode: `users.strict_logbook` (default `false`) and `strict_logbook_since`
  (migration 79; not on the Go model, read and written by `LogbookRepository`). `since` is
  when the mode was last switched on; revision history starts there. See
  [DOMAIN.md](./DOMAIN.md#strict-logbook-mode-and-the-flight-audit-trail).
- Display preferences: `TimeDisplayFormat` (`HH:MM` vs decimal hours), `DateFormat`,
  `ClockFormat` (`24h` | `12h` for times of day; default `24h`), `DecimalSeparator`, `PreferredLocale` (drives localized emails — `en`/`de`),
  `LogbookTerms` (`localized` | `english`; default `localized` — `english` keeps flight-time
  column headings, pilot functions and crew roles in English under a non-English
  `PreferredLocale`; display only).
- Home airport: `HomeAirport` (`users.home_airport`, nullable, migration 84) — an airport
  database identifier the user picked. When set it is the Reports home base; `NULL` falls
  back to the most-visited airport.
- Recency indicators: `RecencyPerModel`, `RecencyPerRegistration` — which informational
  90-day landing recency views the client shows.
- Flights-list columns: `FlightListColumnMode` (`auto` | `custom`) and
  `FlightListColumns`. In `auto` — the default, and what every existing account keeps —
  the client picks the optional columns from the flights on the page, so an unused column
  (IFR time for a VFR-only pilot) never takes up width. In `custom` the list is the
  user's own choice, and an empty list legitimately means "none of the optional columns",
  which is why the mode is a separate field rather than encoded as an empty list.
  `models.FlightListColumns` is the allowed vocabulary and the canonical display order;
  `NormalizeFlightListColumns` (applied in `AuthService.UpdateUser`) deduplicates,
  reorders and drops unknown keys, so the column never stores something the clients
  cannot render. The always-present columns — date, route, aircraft, total time — are
  deliberately not part of the vocabulary. Besides times, function, landings and remarks
  it covers the people on a flight (`picName`, `instructorName`, `crew`) and other details
  (`takeoffLandingTime`, `takeoffs`, `approaches`, `approachTypes`, `holds`, `distance`,
  `waypoints`, `launchMethod`, `fstdType`, `checks`, `signed`, `endorsements`,
  `instructorComments`).

Sensitive fields (`PasswordHash`, `TwoFactorSecret`, `RecoveryCodes`,
`FailedLoginAttempts`, `LockedUntil`) are tagged `json:"-"` so they never leak through the
API.

### License (`internal/models/license.go`, migrations 4, 17, 19, 79)

A pilot license such as EASA PPL or FAA CPL. Key fields: `RegulatoryAuthority`
(e.g. `EASA`, `FAA`), `LicenseType`, `LicenseNumber`, `IssueDate`, `IssuingAuthority`,
`RequiresSeparateLogbook`, and `IssuingCountry` (migration 79, nullable `CHAR(2)` ISO 3166-1
alpha-2, upper case, CHECK `^[A-Z]{2}$`). The country is never inferred; the licence rule registry
reads it, and a licence without one never switches strict logbook mode on. A user may hold
several licenses.

### ClassRating (`internal/models/class_rating.go`, migrations 20, 68, 72, 73)

A class/type rating attached to a license. `ClassType` is an enum:

| Value | Meaning |
| --- | --- |
| `SEP_LAND` / `SEP_SEA` | Single-Engine Piston (land/sea) |
| `MEP_LAND` / `MEP_SEA` | Multi-Engine Piston (land/sea) |
| `SET_LAND` / `SET_SEA` | Single-Engine Turbine (land/sea) |
| `TMG` | Touring Motor Glider |
| `IR` | Instrument Rating |
| `OTHER` | Anything else |
| `GLIDER` | Sailplane / glider (migration 68) |
| `ULTRALIGHT` | Ultralight / microlight (migration 68) |
| `GYROPLANE` | Gyroplane, EASA GPL (migration 73) |

`ExpiryDate` drives both notifications and the currency engine's expiry-anchored windows.

`ul_kind` (migration 72, nullable, CHECK-constrained) is the ultralight kind an `ULTRALIGHT`
rating covers — `THREE_AXIS`, `WEIGHT_SHIFT`, `GYROPLANE`, `HELICOPTER`, `POWERED_PARAGLIDER`
or `SAILPLANE` — and is cleared on any other class. NULL is evaluated as `THREE_AXIS`. See
[DOMAIN.md](./DOMAIN.md#ultralights).

### LicencePrivilege (`internal/models/licence_privilege.go`, migration 82)

An authorisation on a licence beside its class ratings, in `licence_privileges`. `kind` is
CHECK-constrained; the only kind is `UL_PASSENGER_AUTH`, the German ultralight passenger
authorisation (LuftPersV §84a). `detail`, `issued_on`, `expires_on` and `notes` are nullable.
Rows are deleted with their licence or user.

### Aircraft (`internal/models/aircraft.go`, migrations 12, 21, 22, 24, 36, 65, 72, 73, 80)

A user's aircraft: registration, type, make, model, and a class (e.g. `SEP_LAND`) that
links flights in that aircraft to the right currency bucket. `aircraft_class` is free text
(up to 30 characters); the API documents these well-known values, and anything else is a
custom class:

| Value | Meaning |
| --- | --- |
| `SEP_LAND` / `SEP_SEA` | Single-engine piston (land/sea) |
| `MEP_LAND` / `MEP_SEA` | Multi-engine piston (land/sea) |
| `SET_LAND` / `SET_SEA` | Single-engine turboprop (land/sea) |
| `MET_LAND` / `MET_SEA` | Multi-engine turboprop (land/sea), e.g. King Air, Twin Otter on floats |
| `SEJ_LAND` | Single-engine jet |
| `MEJ_LAND` | Multi-engine jet (turbofan or turbojet) |
| `TMG`, `GLIDER`, `ULTRALIGHT`, `GYROPLANE` | As the class rating types of the same name |

Currency matches the class case-insensitively against class rating types, and a
licence-scoped logbook keeps only aircraft whose class equals one of the licence's class
ratings. `MET_*`, `SEJ_LAND` and `MEJ_LAND` have no matching `ClassType`, since EASA rates
these aeroplanes by type and type ratings are not modelled, so flights in them feed no
EASA class-rating currency and fall outside a licence-scoped logbook, as a custom class
does. FAA §61.57 currency pools them into the FAA airplane class: `MET_*` and `MEJ_LAND`
count toward `MEP_*` ratings, `SEJ_LAND` toward `SEP_LAND`/`SET_LAND` (see
[DOMAIN.md](./DOMAIN.md#credited-classes)).
The EASA logbook buckets single-pilot time by engine count: a class starting with `ME` is
SP-ME, everything else SP-SE (`flightrules.PilotingCategoryFor`). Equipment flags capture
complex/high-performance/tailwheel characteristics. `IsMultiPilot` (migration 65) records
that the type is certificated for a minimum crew of two pilots; it is what makes co-pilot
and multi-pilot time loggable, and `aircraft_class` cannot stand in for it because that
column is free-form and describes engines and land/sea rather than required crew (see
[DOMAIN.md](./DOMAIN.md#who-may-log-co-pilot-time)). `Registration` is stored in the
canonical notation of its state of registry (`pkg/registration`) — the same normalisation
`Flight.AircraftReg` gets, since the two are joined by this string. See
[AIRCRAFT_REGISTRATIONS.md](./AIRCRAFT_REGISTRATIONS.md).

`ul_kind` (migration 72, nullable, CHECK-constrained) is the ultralight kind of an aircraft
classed `ULTRALIGHT` — the rating kinds plus `THREE_AXIS_MOTORGLIDER` — and is cleared when the
class is anything else. It decides which ultralight flights count toward German UL ratings and
EASA SEP/TMG crediting (FCL.035(a)(4)); see [DOMAIN.md](./DOMAIN.md#ultralights).

`mtom_kg` (migration 73, nullable, 1–1,000,000) is the maximum certificated take-off mass in
kilograms. FCL.035(a)(5) credits an `ULTRALIGHT` gyroplane of at least 450 kg toward GPL
recency; see [DOMAIN.md](./DOMAIN.md#gyroplanes-gpl). Migration 73 also normalises free-text
`GYROPLANE`, `GYROCOPTER` and `TRAGSCHRAUBER` aircraft classes to `GYROPLANE`.

`valid_from` / `valid_to` (migration 80, nullable `DATE`, inclusive, NULL open-ended) bound
the days the registration identified this aircraft, because a registration can be reissued
to a different airframe or type (N123AB as a C172, later as a PA-16). Migration 80 replaced
the unique `(user_id, registration)` index with the exclusion constraint
`aircraft_registration_validity_excl` (`btree_gist`): ranges of the same user and
registration may not overlap, so any flight date resolves to at most one fleet entry, and an
entry with both bounds NULL stays the only one for its registration. `aircraft_validity_order`
rejects `valid_from > valid_to`. Every join from `flights` to `aircraft` matches
`f.date BETWEEN COALESCE(valid_from, '-infinity') AND COALESCE(valid_to, 'infinity')` in
addition to the registration, and the Go-side lookups go through `service.FleetIndex`; see
[AIRCRAFT_REGISTRATIONS.md](./AIRCRAFT_REGISTRATIONS.md#one-registration-several-airframes).

### Credential (`internal/models/credential.go`, migration 9)

Non-license documents with expiry dates. `CredentialType` enum includes medicals
(`EASA_CLASS1_MEDICAL`, `FAA_CLASS3_MEDICAL`, `EASA_LAPL_MEDICAL`, …), language proficiency
(`LANG_ICAO_LEVEL4/5/6`), security clearances (`SEC_CLEARANCE_ZUP`, `SEC_CLEARANCE_ZUBB`),
the German radio certificates (`RADIO_BZF2`, `RADIO_BZF1`, `RADIO_AZF` — three separate
certificates, not levels of one, and none of them expires), and `OTHER`. These feed expiry
notifications.

### DocumentFile (`internal/models/document_file.go`, migrations 57, 59)

Reference photos and scans attached to a licence **or** a credential — never both, never
neither (`document_files_one_subject`). Two nullable FKs rather than a polymorphic
`(subject_type, subject_id)` pair, so deleting the parent document cascades its files
away for real. Migration 59 renamed the table from `document_images` when PDFs were
added; the data, indexes and foreign keys carried over unchanged.

- `data BYTEA` holds the raw bytes. Postgres TOASTs the payload out of line, and every
  query except the single-file download uses an explicit column list that omits it, so a
  listing never reads it.
- Bounded by design: at most 5 MB (`byte_size` CHECK) and 5 files per document. The
  per-document cap is enforced by counting and inserting inside one transaction that first
  takes `SELECT … FOR UPDATE` on the owning licence/credential row, so concurrent uploads
  to the same document serialize on that row and cannot both take the last slot. Putting
  the count in the `INSERT`'s `WHERE` clause is *not* sufficient on its own: under READ
  COMMITTED the subquery reads the statement snapshot and takes no lock.
- `content_type` is restricted to `image/jpeg`, `image/png` and `application/pdf`, and is
  derived from the stored bytes rather than from what the uploader declared.
- `width`/`height` are the image's pixel dimensions and are **null** for formats without
  intrinsic dimensions — a PDF's pages carry their own size in points, so no single number
  describes the file.
- Kept in Postgres rather than an object store because the self-hosted deployment has one
  database and no guaranteed blob backend; these inherit its backup/restore and cascade
  behaviour instead of needing a second story for identity-document scans.

The two families are **not** verified alike, and that difference decides how they are
served. An image's header is decoded and its declared dimensions capped. A PDF cannot be:
nothing in the standard library parses one, so the check is the `%PDF-` signature plus a
`%%EOF` trailer, and the size cap does the rest. Because a PDF is also an active format —
scripts, embedded files — it is always served with `Content-Disposition: attachment` and
is never rendered inside the application's own origin. See
`models.ContentTypeIsInlineSafe`.

The whole feature is switchable: `DOCUMENT_FILES_ENABLED=false` makes every file endpoint
answer 403 without touching the stored rows.

### Contact (`internal/models/contact.go`, migrations 15, 60)

Reusable people (instructors, fellow crew). Referenced by flights so names don't have to
be retyped; supports search.

**A contact is identified by its name**, unique per user, case-insensitively and ignoring
surrounding whitespace (`idx_contacts_user_lower_name`, migration 60, which also merged
the duplicates that had accumulated before it). The role is *not* part of that identity —
it lives on `FlightCrewMember`, so one contact is free to be PIC on one flight and
Instructor on the next.

Contacts are created automatically: every path that writes crew rows (flight create,
flight update, spreadsheet import, backup restore) runs the crew names through
`ContactService.CrewLinker` first, so the address book is a function of the logbook rather
than of which entry point the pilot used. `POST /contacts` is for filling in email and
phone, and returns 409 on a name that already exists rather than creating a second row.

### Flight (`internal/models/flight.go`, migrations 5–8, 14, 16, 23, 25, 30–32, 63, 66, 79)

The central record. It holds **two kinds of row**, told apart by `IsSimulator`: a flight,
and an FSTD (simulator) session. See
[DOMAIN.md](./DOMAIN.md#fstd-simulator-sessions) for the rules. Highlights (all durations
are **integer minutes**):

- **Identity / context**: `Date`, `AircraftReg` (canonicalised the same way as
  `Aircraft.Registration` — see above), `AircraftType`, `DepartureICAO`,
  `ArrivalICAO`, `Route` (comma-separated ICAO waypoints).
- **Block / event times** (`HH:MM:SS`, UTC): `OffBlockTime`, `OnBlockTime`,
  `DepartureTime`, `ArrivalTime`.
- **Function times** (minutes): `TotalTime`, `PICTime`, `DualTime`, `NightTime`,
  `IFRTime`, `SoloTime`, `CrossCountryTime`, `SICTime`, `DualGivenTime`,
  `SimulatedFlightTime`, `GroundTrainingTime`, `MultiPilotTime` (EASA AMC1 FCL.050 col 10),
  `ActualInstrumentTime`, `SimulatedInstrumentTime`.
- **Declared function times** (migration 66, minutes, never auto-derived): `PICUSTime`
  (PIC under supervision), `SPICTime` (student PIC), `ExaminerTime`, `ReliefTime` (cruise
  relief co-pilot). PICUS/SPIC/relief join the function-time sum and are carved out of the
  derived PIC/SIC/dual time; examiner time overlays like `DualGivenTime`. See
  [DOMAIN.md](./DOMAIN.md#declared-function-times-picus-spic-examiner-relief).
- **Booleans**: `IsPIC`, `IsDual`. Both may be set on one flight (PIC while receiving
  instruction, 14 CFR §61.51(e)(1)(i)); migration 81 dropped the `pic_dual_exclusive`
  check. See [DOMAIN.md](./DOMAIN.md#pic-while-receiving-instruction-faa).
- **Takeoffs/landings**: `LandingsDay`, `LandingsNight`, `AllLandings` (auto),
  `TakeoffsDay`, `TakeoffsNight` (auto: one per landing, split by sunset/sunrise at departure).
- **Auto-calculated**: `SoloTime`, `CrossCountryTime`, `Distance` (NM, from airport
  coordinates). `NightTime`, `CrossCountryTime`, the takeoff/landing splits, `SICTime` and
  `MultiPilotTime` each carry an `*Override` flag (`night_time_override` and
  `cross_country_time_override` from migration 67) so a manual edit is preserved against
  re-calculation. The flags are serialised in the backup payload and reported on every
  flight response; see [DOMAIN.md](./DOMAIN.md#manual-overrides).
- **Instrument/IPC**: `Holds`, `ApproachesCount`, `Approaches` (structured
  `ApproachEntry{Type, Airport, Runway}` per FAA §61.51(g)(3)), `IsIPC`,
  `IsFlightReview`, `IsProficiencyCheck`.
- **Crew/instruction**: `PICName`, `InstructorName`, `InstructorComments`,
  `CrewMembers` (`FlightCrewMember`), `Endorsements`.
- **FSTD session** (EASA AMC1 FCL.050 cols 20–22): `IsSimulator` (migration 64),
  `FSTDType`, `SimulatedFlightTime` (the session duration). On a session every
  flight-time column is 0 and `AircraftReg`, the route and the block times are empty —
  a training device is not flown between places and its time is never summed with flight
  time. Migration 64 also adds the partial indexes the aggregate queries use.
- **Passenger flight** (migration 65): `IsPassenger` marks a flight the user was carried
  on rather than crewed — another person is pilot-in-command and the operation carries no
  co-pilot seat the user may occupy. The route, block times and `Distance` survive as the
  record of the trip; `TotalTime` and every pilot-function, landing and instrument column
  are 0. Derived on save from the crew list and the aircraft's `IsMultiPilot`, never sent
  by clients. `SICTimeOverride` (migration 65) marks a co-pilot time the pilot declared,
  distinguishing it from one derivation wrote, so `POST /flights/recalculate` can correct
  its own earlier output. See
  [DOMAIN.md](./DOMAIN.md#who-may-log-co-pilot-time).
- **Excluded from aggregates**: every aggregate query carries
  `NOT is_simulator AND NOT is_passenger` — the SQL counterpart of
  `flightrules.CountsAsFlightTime`.
- **Gliders**: `LaunchMethod` (`winch`, `aerotow`, `self-launch`, `car`, `bungee`); see
  [SAILPLANES.md](./SAILPLANES.md).
- **Free text**: `Remarks`.
- **History** (migration 79): in strict logbook mode every committed change and every delete
  of a flight is kept in `flight_revisions`; see
  [Flight audit trail](#flight-audit-trail-internalmodelslogbookgo-migration-79).

Validation: `IsValid()` checks required fields — which differ by row kind;
`ValidateTimeDistribution()` enforces function-time consistency, including
`PICTime + PICUSTime + SPICTime + SICTime + DualTime + ReliefTime <= TotalTime` (see
[DOMAIN.md](./DOMAIN.md#flight-validation)).

### FlightCrewMember (migration 15)

Associates contacts/named people with a flight in a specific role. There is no uniqueness
constraint across `(flight_id, contact_id)`: the same person may hold several roles on one
flight.

`name` is denormalised — it is the name **as logged**, and it is what exports and
PIC-of-record resolution read. Consequences:

- Renaming a contact rewrites `name` on the crew rows that reference it, so correcting a
  misspelling also corrects the logbook. Rows belonging to flights with a completed
  instructor signature are excluded, exactly as the bulk aircraft-registration rename is
  (`ContactRepository.UpdateWithCrewRename`).
- Merging contacts (`ContactRepository.Merge`) moves `contact_id` to the surviving contact on
  the crew rows and `flight_signatures` rows of the merged ones, before deleting them. Crew
  rows of unsigned flights also take its `name`, including unlinked rows logged under a
  merged contact's name, and a row that then repeats the same person, name and role on one
  flight is removed. Crew rows of signed flights keep their `name`.
- Deleting a contact sets `contact_id` to NULL and leaves `name` untouched, so no logbook
  content is lost. Deleting is therefore always permitted.

### Flight audit trail (`internal/models/logbook.go`, migration 79)

Four tables, all `user_id`-scoped with `ON DELETE CASCADE`, plus one transient table:

| Table | Purpose |
| --- | --- |
| `flight_revisions` | One row per recorded change: the flight (`snapshot`, `to_jsonb` of the `flights` row with snake_case keys) and its crew (`crew_snapshot`, `[{name, role, contactId}]`) **as they were before** the change. `kind` is `update` or `delete` (a delete revision is the void record). `source` is `user_edit`, `recalc`, `aircraft_rename`, `contact_rename`, `import` or `unknown`; `reason` and `is_correction` come from the change context. `flight_id` has no foreign key, so a revision outlives its flight. `UNIQUE (flight_id, revision_no)`. Append-only: a trigger refuses `UPDATE` and `DELETE` unless the owning user row is gone. |
| `flight_revision_pending` | Pre-images held by the current transaction; emptied at commit. Not user content. |
| `logbook_mode_events` | Every switch of strict mode: `strict`, `trigger` (`licence`, `manual`, `import`), the saving `license_id`, `created_at`. |
| `logbook_certifications` | "Certified through" statements: `certified_through` (date) and `certified_at`. |

`flight_signatures.signed_fields_hash` (nullable) holds the SHA-256 of the flight fields the
signature attested.

### FlightBaseline (`internal/models/flight_baseline.go`, migrations 38, 66)

Pre-existing totals carried over from a paper logbook or another system, so statistics
and totals reflect a pilot's full history without entering every historical flight.
Applied by `GET /users/me/statistics` and by the `totals` of `GET /reports/analytics`
whenever the requested range reaches back to the snapshot's cutoff date. Migration 66
adds the carried-forward declared function times (`picus_minutes`, `spic_minutes`,
`examiner_minutes`, `relief_minutes`).

### CustomCurrencyRule (`internal/models/custom_currency.go`, migrations 46, 47, 48)

A user-authored currency definition. The rule body — a rolling `window`, optional `filters`
and one or more `requirements` — is stored as JSONB in `definition` and validated against a
controlled vocabulary of metrics, filter fields and operators (`ValidFilterFields`,
`TimeMetrics`, `CountMetrics`) rather than being free-form. `enabled` (migration 47) pauses a
rule without deleting it; `notify` (migration 48) is a per-rule opt-in to expiry mail.

Sharing is opt-in: `is_shared` with a unique `share_token` exposes a read-only projection that
another user can import, and `imported_from` records the source rule (`ON DELETE SET NULL`, so
deleting the original leaves the copy intact). The token is unique per installation, which is
why the JSON export deliberately omits sharing state — a restored rule is private until shared
again.

### CustomReport (`internal/models/custom_report.go`, migration 69)

A user-saved flight filter (`CustomReportFilter`, mirroring the `GET /flights` query
parameters) plus a `groupBy` dimension and a `metric`, stored as JSONB in `definition` and
validated against a controlled vocabulary (`ReportGroupings`, `ReportMetrics`) rather than
free-form. `name` is at most 120 runes; an account holds at most 100 reports
(`customreport.MaxReportsPerUser`). `position` (index `(user_id, position)`) is the display
order set by `PUT /reports/custom/order`; new reports are appended after the highest existing
`position`. Aggregation runs as a single `GROUP BY` CTE over `flights`
(`internal/repository/postgres/custom_report.go`) reusing `appendFlightFilters`, the same
filter builder `GET /flights` uses.

## Auth, session, and notification tables

| Entity | Model | Migration | Purpose |
| --- | --- | --- | --- |
| RefreshToken | refresh token repo | 2, 63 | One link in a session's token chain (stored hashed); `session_id` groups the chain |
| PasswordResetToken | — | 3 | Single-use password reset (1h) |
| EmailVerificationToken | — | 40 | Single-use email verification (24h) |
| WebAuthnCredential | `webauthn.go` | 37 | Registered passkeys (public key, sign count, transports) |
| WebAuthnSession | `webauthn.go` | 37, 51 | Transient ceremony state, keyed by `sha256(handle)`; consumed exactly once via `DELETE … RETURNING` |
| OIDCIdentity | `oidc.go` | 52 | Links an external `(issuer, subject)` to a local user; only present in OIDC mode |
| OIDCLoginState | `oidc.go` | 52 | Pending authorization request — nonce and PKCE verifier, keyed by `sha256(state)` and bound to the originating browser by `sha256(cookie)` |
| OIDCHandoffCode | `oidc.go` | 52 | Single-use code bridging the provider redirect to the SPA's token request, keyed by `sha256(code)` |
| EmailDeliveryEvent | `email_delivery.go` | 56, 87 | Log of send attempts: recipient, message type, SMTP outcome and reply code. Kept for 24 hours, and deleted with the account |
| EmailSuppression | `email_delivery.go` | 56, 87 | Addresses that refused mail permanently; keyed by lower-cased address. Consulted before every send. Kept until lifted, or until the account with that address is deleted |
| NotificationPreference | `notification.go` | 10, 33 | Per-category opt-in + warning windows |
| NotificationLog | `notification.go` | 10, 33, 77 | Claimed notifications (dedup) and the sent history |

Token-style tables store hashes, never raw secrets. See [AUTHENTICATION.md](./AUTHENTICATION.md)
and, for the OIDC tables, [OIDC.md](./OIDC.md).

`notification_log` holds one row per notice, unique on `(user_id, notification_type,
reference_id, days_before_expiry, expiry_reference_date)` (`idx_notification_log_dedup`);
since migration 77 all five columns are `NOT NULL`, so the index holds for every row on
any PostgreSQL version. `expiry_reference_date` is the date the notice concerns: the expiry
date (last valid day) for warnings and for revalidation notices on a rating with an expiry
date, the first non-current day for currency and custom-rule lapse notices, and
`0001-01-01` (`models.NeverCurrentDate`) for an item that was never current.
`days_before_expiry` is the warning threshold, `0` for a lapse notice. `skipped = true`
marks a farther warning threshold recorded as satisfied without a mail; the history
endpoint leaves those rows out. The checker inserts the row before sending
(`ClaimNotification` / `ClaimLapseNotification`, `INSERT … ON CONFLICT DO NOTHING`) and
deletes it when the send fails (`ReleaseNotification`); a lapse claim is also refused when
a row for the same item with a date on or after the lapse date exists. Migration 77
backfilled rows written before it: a `NULL` `reference_id` became the nil UUID, a `NULL`
`days_before_expiry` became `0`, a revalidation row's `NULL` date became the rating's
current expiry date, any other `NULL` date became the UTC date the row was sent, and rows
that then collided kept the earliest. The down migration restores the nullable columns
but not the backfilled values.

`refresh_tokens` models **sessions**, not just tokens (migration 63). A session is one
signed-in device; rotation replaces the token but keeps the session:

| Column | Purpose |
| --- | --- |
| `session_id` | Stable across rotation — every token minted from a login carries it. A session is live while it holds an unrevoked, unexpired row |
| `device_label`, `user_agent`, `ip_address` | Client details captured at each write, so the profile screen can name a device. Client-supplied and therefore advisory |
| `last_used_at` | Stamped across the whole chain on each refresh; the ordering the per-user session cap evicts by |
| `rotated_at` | Set when a token is **superseded by a refresh**, and only then. Inside `REFRESH_REUSE_GRACE` such a token is still accepted while its session holds a live row, which is what stops two tabs refreshing at once from evicting each other |
| `revoked_at` | Set on **any** revocation. A token revoked outright before any rotation has `revoked_at` without `rotated_at` and gets no grace; a superseded token whose session was later revoked keeps `rotated_at` but gets no grace either, because the session holds no live row |

`rotated_at` and `revoked_at` are deliberately separate: collapsing them would give a
logged-out token a working grace window. The rules are binding across both repos and live in
[SESSION_CONTRACT.md](./SESSION_CONTRACT.md).

`RetentionService` (`internal/service/retention.go`) sweeps at startup and then hourly:

- A session that holds no live row is deleted, with its whole token chain, 24 hours after it
  ended.
- In a session that is still live, rows that stopped being usable more than 24 hours ago keep
  their place in the chain but lose `ip_address` and `user_agent`. The rows themselves are what
  replay detection matches against, so they are not deleted.
- `email_delivery_events` rows are deleted after 24 hours.

The `delete_user_email_records` trigger (migration 87) removes an account's delivery events and
its suppression entry when the `users` row is deleted, whichever code path deletes it.

The `redact_audit_log_of_deleted_account` trigger (migration 89) removes `email` and `name`
from `admin_audit_log.details` for entries about that account and adds `deletedUserId`, its
former id. The entries themselves stay. The migration removes both fields from entries whose
account was already gone; its down migration cannot bring them back.

`users.verification_reminder_sent_at` (migration 56) records when the follow-up
verification email went out. It is the clock the unverified-account reaper counts
from — not `created_at` — and is written and read only by the reaper's own
queries, which is why it has no field on `models.User`. A partial index
(`WHERE email_verified = FALSE`) keeps each sweep proportional to the number of
accounts stuck unverified rather than to the size of the users table. See the
lifecycle in [AUTHENTICATION.md](./AUTHENTICATION.md).

The three OIDC tables exist on every deployment but stay empty unless
`OIDC_ISSUER` is set. Accounts provisioned through OIDC are ordinary `users`
rows with an **empty** `password_hash`, which bcrypt can never match; every
foreign key elsewhere in the schema still points at `users(id)`.

## Cloud backup tables

| Entity | Model | Migration | Purpose |
| --- | --- | --- | --- |
| BackupDestination | `backup.go` | 39 | Provider config (S3/SFTP/WebDAV), schedule, retention; credentials AES-256-GCM encrypted |
| BackupRun | `backup.go` | 39 | History of backup attempts and outcomes |

See [FEATURES.md](./FEATURES.md#cloud-backups).

## Platform-wide tables

| Entity | Migration | Purpose |
| --- | --- | --- |
| AdminAuditLog | 27 | Records admin actions for accountability |
| SystemAnnouncement | 29 | Platform-wide banners shown to users |
| IdempotencyRecord (`idempotency.go`) | 52 | Replay records for mutating requests carrying an `Idempotency-Key`; see below |

`legal_acceptances` (migration 88) records which version of the operator's terms and privacy
policy an account accepted, and when: `(user_id, document, version, accepted_at)`, keyed by the
first three, cascade-deleted with the user. See [LEGAL_DOCUMENTS.md](./LEGAL_DOCUMENTS.md).

`idempotency_keys` is keyed by `(user_id, idempotency_key)` and is deliberately
disposable — no UUID primary key, no `updated_at`, cascade-deleted with the user, and
swept once everything older than `IDEMPOTENCY_TTL` (24 h) has expired. A row is claimed
before its request runs (`state = 'in_progress'`) and finalized with the captured
response afterwards (`state = 'completed'`); `created_at` doubles as a fencing token, so
only the request that took a claim may finalize or release it. `request_hash` is a
SHA-256 over method, path+query and body, which is what lets one key reused for a
different payload be refused rather than silently answered. A completed row with a NULL
`response_status` means the response was too large to store — the write happened, so the
retry is refused rather than re-executed. See
[API.md](./API.md#idempotent-writes).

## Delta-sync indexes

Migration 53 adds `(user_id, updated_at DESC)` to `flights`, `aircraft`, `contacts`,
`credentials` and `licenses`. These back the `updatedSince` query parameter on the
corresponding list endpoints, which compiles to `AND updated_at > $n` alongside the
existing `user_id = $1` predicate — without the composite index every incremental pull
would scan the user's whole logbook, which is the cost the parameter exists to remove.
The leading `user_id` keeps the indexes usable for the plain user-scoped listing as well.
See [API.md](./API.md#delta-sync-updatedsince).

`updated_at` is maintained on all five tables: by the shared `update_updated_at_column()`
trigger on `flights`, `aircraft`, `credentials` and `licenses`, and by an explicit
assignment in the repository for `contacts`.

## Deletion tombstones

Migration 54 adds `deletion_tombstones` — `(user_id, entity_type, entity_id, deleted_at)`
— which is what `GET /sync/deletions` serves. `updatedSince` can only report records that
still exist, so without this a deleted flight is indistinguishable from one that never
changed.

Rows are written by an `AFTER DELETE` trigger (`record_deletion_tombstone()`) on
`flights`, `aircraft`, `contacts`, `credentials` and `licenses`, not by the repositories.
Deletions reach the database by several independent routes — the multi-table wipe behind
`DeleteAllUserData` (`UserContentRepository`), the admin user delete, and
`ON DELETE CASCADE` — so a Go-side
implementation would have to be remembered at every one of them, now and in future. The
trigger also runs inside the deleting transaction, so a tombstone cannot go missing after a
delete the client was told succeeded.

The trigger deliberately skips rows whose owning user no longer exists. `DELETE FROM users`
removes the parent row before its cascade fires, so every cascaded child delete sees no
user — which is exactly when a tombstone is pointless (the account is gone; no client will
sync it again) and would otherwise strand rows referencing a deleted user.

A unique index on `(user_id, entity_type, entity_id)` keeps one tombstone per record; the
insert is an upsert, so deleting an id that was somehow recreated refreshes the stamp
rather than duplicating the entry. Reads are served by `(user_id, deleted_at, id)` — the
trailing `id` is what makes paging deterministic when a bulk delete stamps thousands of
rows with a single transaction timestamp.

Retention is bounded by `TOMBSTONE_RETENTION` (default 90 days) and swept hourly by
`DeletionService.StartReaper`. A client whose watermark predates the horizon is told so via
`watermarkExpired` rather than silently missing a delete. See
[API.md](./API.md#deletions-get-syncdeletions).

## Schema & migration strategy

- Migrations are **ordered, paired** files (`NNNNNN_name.up.sql` / `.down.sql`) in
  `db/migrations/`, managed by [`golang-migrate`](https://github.com/golang-migrate/migrate).
- They are applied **automatically at application startup** (`m.Up()` in `cmd/api/database.go`,
  treating `ErrNoChange` as success). You can also run them manually via the Makefile
  targets (`make migrate-up`, `make migrate-down`, `make migrate-create`).
- **Never edit an applied migration.** Add a new migration to evolve the schema. The
  history is itself documentation of how the model evolved — e.g. migration 18 detached
  flights from licenses, migration 31 converted all time columns to integer minutes,
  migration 33 reworked the notification system into per-category preferences.

### Conventions

- Tables: `snake_case`, plural. Columns: `snake_case`. Booleans: `is_*`. Foreign keys:
  `{entity}_id`. Timestamps: `created_at` / `updated_at` (UTC).
- Primary keys are UUIDs.
- User-owned rows cascade-delete with the user.
- Durations are stored as `INTEGER` minutes (migration 31) — see
  [DOMAIN.md](./DOMAIN.md#time-and-duration-handling).
- Structured sub-data (e.g. flight approaches) is stored as JSON.

> When you add or change a migration, update this document and
> [DOMAIN.md](./DOMAIN.md) if the change affects domain rules.

## Flight time sources and meter readings (migration 000083)

- `users.default_flight_time_method`: non-null `block`, `hobbs`, or `manual`, default `block`.
- `flights.flight_time_method`: non-null `block`, `hobbs`, or `manual`, default `block`.
- `flights.hobbs_start_tenths` / `hobbs_end_tenths`: nullable integers in meter tenths,
  bounded to 0..99999999; ordered when both supplied, required when calculating from Hobbs.
  An observed reading may remain on a non-simulator flight after switching sources.
- `flights.total_time`: unchanged integer-minute recorded total. No historical durations are
  rewritten during migration. Existing manual/imported totals remain intact.

The existing flight insert/update/list/detail, JSON backup restore and audit snapshots retain
these fields. No new user-owned table is introduced. The down migration refuses rollback
while non-block sources/preferences or PIC/dual overrides exist, preventing silent loss of meter data; export
and explicitly convert those records/preferences before downgrading.

- `flights.manual_total_time`: nullable original positive integer-minute duration, required for
  entered flights and optional as a recorded-total override when a calculated source is selected. Migration does not convert legacy manual `total_time` overrides to this source.
- `flights.pic_time_override` / `dual_time_override`: false by default; retain independently entered
  minute credits. Existing rows preserve crew-based behavior and PIC-while-dual declarations.
  The flags never mark PIC and dual minutes as shared: currency's `pic_dual_overlap_minutes`
  counts only rows with `is_pic AND is_dual`.
