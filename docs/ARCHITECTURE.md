# Architecture

NinerLog API is a layered, dependency-injected Go service built on Gin. This document
explains the layers, how a request flows through them, how packages relate, and how the
application is wired together at startup.

## Layered architecture

The codebase follows a classic **handler → service → repository** layering. Each layer
depends only on the layer beneath it (and on `models`), which keeps business logic
testable and independent of HTTP and SQL details.

```mermaid
flowchart TD
    H["<b>HTTP / Transport</b> — internal/api/handlers, middleware<br/>Gin handlers (one method per OpenAPI operation)<br/>Parse/validate requests, map errors → HTTP status codes<br/>Middleware: auth, metrics, rate limit, CORS, recovery, …"]
    S["<b>Business logic</b> — internal/service (+ sub-packages)<br/>All domain rules, validation, calculations, orchestration<br/>Owns ownership checks, sentinel errors<br/>Sub-engines: currency/, flightcalc/, flightrules/, cloudbackup/, customreport/"]
    R["<b>Data access</b> — internal/repository (+ postgres/)<br/>Interfaces in repository/, PostgreSQL impl in postgres/<br/>Parameterized SQL only; returns domain models"]
    M["<b>Domain models</b> — internal/models<br/>Plain structs + validation helpers; no I/O"]
    P["<b>pkg/</b> — shared, dependency-light utilities<br/>jwt, hash, duration, cryptoutil, email, solar"]

    H --> S --> R --> M
    P -.-> H
    P -.-> S
    P -.-> R
```

### Why these boundaries

- **Handlers never touch SQL.** They call services. This means transport concerns
  (status codes, JSON shapes) stay out of business logic.
- **Services never import Gin.** They take `context.Context` and plain arguments, so the
  same logic is reused by background jobs (notifications, backups) and by HTTP handlers.
- **Repositories are interfaces.** Services depend on the interfaces in
  `internal/repository`, not the PostgreSQL implementation in
  `internal/repository/postgres`. Tests substitute mocks/fakes.

## Request lifecycle

A typical authenticated request (e.g. `POST /api/v1/flights`) flows like this:

```mermaid
flowchart TD
    C[Client] -->|HTTP request| GR
    GR["Gin router (cmd/api/router.go)<br/>global middleware chain:<br/>Metrics → Recovery(+metrics) → gin.Logger → CORS → SecurityHeaders"]
    GR --> G
    G["/api/v1 group<br/>AuthMiddleware (validates JWT and session state, sets userID; allow-list for public paths)<br/>RecordActivity (throttled users.last_active_at stamp)<br/>Rate limiters: coarse per-user limit on every route,<br/>tighter budgets on /auth, /admin, exports, imports, flight search<br/>RequireLegalAcceptance (403 until the current documents are accepted)"]
    G --> D["Generated route dispatch<br/>(internal/api/generated, registered against APIHandler)"]
    D --> HM["Handler method (internal/api/handlers/flight.go)<br/>requireUserID · bind & validate body · call service"]
    HM --> SV["Service (internal/service/flight.go)<br/>ownership & business-rule validation<br/>auto-calculations (flightrules / flightcalc) · call repository"]
    SV --> RP["Repository (internal/repository/postgres/flight.go)<br/>parameterized SQL against PostgreSQL"]
    RP --> PG[(PostgreSQL)]
    PG -.->|rows → domain model| SV
    SV -.->|model or sentinel error| HM
    HM -.->|JSON + status code| C
```

Errors propagate as **sentinel errors** from services (e.g. `ErrFlightNotFound`,
`ErrUnauthorizedFlight`). Handlers translate them into HTTP status codes; raw internal
errors are never returned to clients.

## Package relationships

```mermaid
flowchart TD
    MAIN["cmd/api (main.go + sibling files)<br/>constructs everything and wires it together"]
    MAIN --> PKG["pkg/* (jwt, hash, email, cryptoutil, …)"]
    MAIN --> AIR["internal/airports (in-memory airport DB, OurAirports + mwgg,<br/>loaded at startup, refreshed daily)"]
    MAIN --> PG["internal/repository/postgres"]
    MAIN --> SVC["internal/service/* (depends on repository interfaces + pkg/*)"]
    MAIN --> HND["internal/api/handlers (APIHandler aggregates all services)"]
    MAIN --> MW["internal/api/middleware (auth, metrics, ratelimit, recovery, …)"]
    MAIN --> GEN["internal/api/generated (oapi-codegen output; route registration)"]

    PG -->|implements| REPO["internal/repository interfaces"]
    SVC --> SUB["service/currency · service/flightcalc · service/flightrules · service/customreport<br/>service/cloudbackup (+provider/{s3,sftp,webdav})"]
```

`internal/api/handlers.APIHandler` is the aggregate struct that holds every service (and
a few repositories it needs directly — `FlightCrewRepository`, plus the read-mostly
`AdminRepository`, `AnnouncementRepository`, `FlightImportRepository`,
`ReportsRepository` and `UserContentRepository`, which back surfaces with no business
logic of their own; see [SQL_LAYERING.md](./SQL_LAYERING.md)). The generated
server interface is implemented by `APIHandler`, so each OpenAPI operation maps to a
method on it. See [API.md](./API.md).

## Application startup and wiring

All composition happens in `cmd/api/`: `main()` in `main.go` runs the steps below in order,
with config in `config.go`, database and migrations in `database.go`, repositories and
services in `wiring.go`, the router in `router.go`, workers in `workers.go` and the server
lifecycle in `server.go`. The startup sequence is:

1. **Load config** from environment (`loadConfig`).
2. **Open the database** and run migrations automatically via `golang-migrate`
   (`m.Up()`, ignoring `ErrNoChange`). Migration SQL lives in `db/migrations/`.
3. **Initialise the airport database** (`airports.Init()`) into memory: the OurAirports
   CSV and the mwgg/Airports JSON are fetched in parallel and merged into one indexed
   snapshot. A failed load is logged, not fatal — lookups return `nil` until a later
   refresh succeeds.
4. **Construct repositories** (PostgreSQL implementations of the
   `internal/repository` interfaces).
5. **Construct services**, injecting repositories and `pkg` utilities
   (`NewAuthService`, `NewFlightService`, `NewLicenseService`, …).
6. **Build the currency engine**: create a registry and register evaluators
   (`EASA`, `FAA`, `Other`, and German UL via `RegisterMulti`), then wrap in
   `currency.NewService`.
7. **Construct optional subsystems** when their configuration is present:
   - **OIDC** service when `OIDC_ISSUER` is set — which also suppresses every local
     credential subsystem below it (see the table).
   - **WebAuthn** service when `WEBAUTHN_RP_ID` is set *and* OIDC is not.
   - **Cloud backup** scheduler when backup credentials key is configured; backup
     providers (`s3`, `sftp`, `webdav`) are registered into a provider registry.
8. **Aggregate services** into `handlers.APIHandler`.
9. **Build the Gin router**: install the global middleware chain, configure trusted
   proxies and forwarded-IP headers, set CORS, expose `/health` and (optionally)
   `/metrics`.
10. **Register routes**: one call to `generated.RegisterHandlersWithOptions` under
    `/api/v1`. Every route the server has is declared in `api-spec/openapi.yaml` and
    registered from it — including the OIDC browser redirects, which are navigations rather
    than JSON operations but are still declared, with their `302` and `Location` header.
    Nothing is registered by hand; `make route-check` enforces that.
11. **Start background workers**: the notification background checker, the airport
    database refresher (`AIRPORT_REFRESH_INTERVAL`, default 24h), the release update
    check (`UPDATE_CHECK_INTERVAL`, default 24h), the import-session reaper, the
    idempotency-record reaper, the deletion-tombstone reaper, the retention
    sweeper (ended sessions and email delivery events), and (optionally) the
    backup scheduler — all bound to a cancellable context.
12. **Serve** with graceful shutdown that stops background workers.

### Optional / feature-flagged subsystems

| Subsystem | Enabled when | Notes |
| --- | --- | --- |
| Metrics (`/metrics`) | `METRICS_ENABLED` not disabled | Prometheus handler + DB-stats collector |
| OIDC single sign-on | `OIDC_ISSUER` set | Mode switch: the provider owns all accounts, and password login, registration, email verification, password reset, TOTP and passkeys are disabled. Discovery is lazy and retried, so the provider may boot after the API. Login state and handoff codes live in Postgres with an expired-state reaper. See [OIDC.md](./OIDC.md) |
| WebAuthn / passkeys | `WEBAUTHN_RP_ID` set and OIDC off | Relying-party id/name/origins from env; ceremony state in Postgres (`WEBAUTHN_SESSION_TTL`, `WEBAUTHN_MAX_OPEN_CEREMONIES`) plus an expired-session reaper |
| TOTP secrets at rest | `TOTP_ENCRYPTION_KEY` set (required in local mode unless `TOTP_ALLOW_PLAINTEXT=true`) | AES-256-GCM; plaintext secrets left from before are encrypted at startup. `GET /admin/config` reports `totpSecretsEncrypted` and `totpPlaintextSecretCount`. See [AUTHENTICATION.md](./AUTHENTICATION.md#secret-storage) |
| Cloud backups | backup credentials key set | Registers S3/SFTP/WebDAV providers + scheduler |
| pprof profiling | `PPROF_ENABLED=true` | Debug profiling server on `PPROF_HOST:PPROF_PORT` (default `127.0.0.1:6060`) |
| Airport DB refresh | `AIRPORT_REFRESH_INTERVAL` ≠ `off`/`0` | Refetches and re-merges both airport datasets on a timer |
| Release update check | `UPDATE_CHECK_ENABLED` not `false` | Reads the newest published GitHub release per component on a timer and serves `GET /admin/update`; the only outbound call the API makes on its own behalf besides the airport datasets |
| Self-service registration | `REGISTRATION_ENABLED` not `false` and OIDC off | Off makes `POST /auth/register` answer 403 `registration_disabled`; `GET /auth/providers` and `GET /admin/config` report `registrationEnabled`. Existing accounts are untouched |
| Legal documents | `LEGAL_DOCS_PATH` holds documents | Terms and privacy policy of the operator, accepted before the logbook can be used. Read at startup; a misnamed file is fatal. See [LEGAL_DOCUMENTS.md](./LEGAL_DOCUMENTS.md) |
| Licence/credential files | `DOCUMENT_FILES_ENABLED` not `false` (legacy `DOCUMENT_IMAGES_ENABLED` still honoured) | Reference photos, scans and PDFs on licences and credentials. Off closes every `/files` endpoint (reads included) with 403 and is reported by `GET /features`; stored rows are untouched |

## Cross-cutting concerns

- **Authentication & authorization** — JWT validated in `middleware.AuthMiddleware`; the
  authenticated `userID` is stored on the Gin context and read by handlers. The same
  middleware checks that the token's session is still live and the account still enabled,
  so a revoked session cannot be used for the rest of the token's lifetime. Admin-only
  routes additionally check `requireAdmin` (the `users.is_admin` flag or the `ADMIN_EMAIL`
  bootstrap address). See [AUTHENTICATION.md](./AUTHENTICATION.md)
  and [SESSION_CONTRACT.md](./SESSION_CONTRACT.md).
- **Rate limiting** — layered and backed by `ulule/limiter`. A coarse per-user limiter
  covers every `/api/v1` route; `RateLimitByPath`, `RateLimitByPathPrefix`, and
  `RateLimitByPathSegment` and `RateLimitByPathWithQueryParam` layer tighter budgets onto specific paths — `/auth`,
  `/admin`, exports and imports, licence/credential file writes (with reads on their own
  larger budget), and free-text flight search (`GET /flights?q=`, which is
  limited separately from the plain listing on the same route). Each limiter is named and
  reports its own rejection and evaluation counters. Budgets are tabulated in
  [API.md](./API.md#security-model); `DISABLE_RATE_LIMIT=true` turns the whole layer off.
- **Idempotent writes** — `middleware.IdempotencyMiddleware` sits after auth and the rate
  limiters. When a mutating request carries an `Idempotency-Key`, it claims a per-user
  record, captures the response, and replays it verbatim on retry so an offline client can
  drain its write queue without creating duplicate logbook entries. Without the header it
  is a pass-through, so existing clients are unaffected. Contract and settings in
  [API.md](./API.md#idempotent-writes).
- **Flight change context** — every write that touches `flights` or `flight_crew_members`
  runs in a transaction that first publishes `repository.ChangeContext` (source, reason,
  correction flag) as transaction-local settings, which the revision triggers of migration 79
  read to record strict-mode history. Services set the context; handlers never touch it. See
  [DOMAIN.md](./DOMAIN.md#how-history-is-captured).
- **Observability** — `middleware.MetricsMiddleware` records request metrics;
  `RecoveryWithMetrics` recovers panics and counts them. See [METRICS.md](./METRICS.md).
- **Security headers** — `middleware.SecurityHeadersMiddleware` sets HSTS, X-Frame-Options,
  etc.
- **Background jobs** — the notification checker and backup scheduler run as goroutines
  started from `cmd/api` (`workers.go`), reusing the same services as the HTTP layer.

## Design principles

1. **OpenAPI-first.** The HTTP contract is defined in `api-spec/openapi.yaml`; Go server
   types and route registration are generated from it. Implement to the spec; never
   hand-edit generated code. See [API.md](./API.md).
2. **Dependency injection via constructors.** No global singletons for services; the
   exception is process-wide read-only data such as the airport database.
3. **Interfaces at the data boundary.** Services depend on repository interfaces, enabling
   unit testing without a database.
4. **Lossless time storage.** Durations are integer minutes everywhere; conversion is a
   display concern handled by `pkg/duration`.
5. **Pluggable engines.** Currency evaluators and backup providers are registered into
   registries, so adding a regulator or a storage backend is a localized change.
