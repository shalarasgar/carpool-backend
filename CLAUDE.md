# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

Go API for Ýolugra, an intercity carpool app for Turkmenistan. Phone + OTP login through an Android SMS gateway phone, profiles, vehicles, trips with intermediate stops, segment-based bookings, reviews, an in-app notification inbox, FCM push, and an admin panel (staff accounts, moderation, analytics).

Sibling folders under `../`: `yolugra` (Flutter app, product docs in `yolugra/docs`), `admin_yolugra` (Flutter web admin panel), `website` (static public site: privacy policy, terms, account deletion; `go run .` builds `public/`), `sms/delivery_sms_sender/delivery_sms_sender` (the Android SMS gateway app). Only this repo and `yolugra` are git repos.

`docs/PROJECT_SPEC.md` is the original brief. Read the relevant section before implementing a feature, and do not add features it does not list (no payments, chat, or maps APIs). The points programme (`internal/bonus`) is the owner's own addition. Where the spec, the README, and the code disagree, the code wins: parts of the README predate auth and push.

## Commands

The Makefile wraps plain Go commands. `make` is often missing on Windows, so the direct form is given.

| Task | Command |
| --- | --- |
| Run the API (loads `.env`) | `go run ./cmd/api` (`make run`) |
| Build | `go build ./...` (`make build` writes `bin/api`) |
| Lint | `go vet ./...` (`make lint`) |
| Unit tests | `go test ./...` (`make test`) |
| One package | `go test ./internal/ride/` |
| One test | `go test ./internal/ride/ -run TestName -v` |
| Postgres only | `docker compose up -d postgres` |
| API + Postgres | `docker compose up --build` (migrates on start) |
| Migrations (needs `migrate` CLI) | `make migrate-up`, `make migrate-down` |
| Regenerate sqlc (needs `sqlc` CLI) | `make sqlc` |

Run `go build ./...`, `go vet ./...`, and `go test ./...` before finishing any change.

Integration and end-to-end tests (`internal/store`, `internal/http`) talk to a real PostgreSQL and skip themselves unless `CARPOOL_TEST_DATABASE_URL` is set. They apply migrations themselves and create their own users, so the database is reusable, but it must exist (`carpool_test` on the compose Postgres):

```bash
# bash / make test-integration
CARPOOL_TEST_DATABASE_URL='postgres://carpool:carpool@localhost:5432/carpool_test?sslmode=disable' go test -count=1 ./internal/store/ ./internal/http/
```

```powershell
$env:CARPOOL_TEST_DATABASE_URL='postgres://carpool:carpool@localhost:5432/carpool_test?sslmode=disable'; go test -count=1 ./internal/store/ ./internal/http/
```

A passing `go test ./...` without that variable says nothing about SQL, locking, or the router against a real database. Run the integration tests after touching `internal/store` or a migration.

The server does not apply migrations unless `MIGRATE_ON_START=true`. They are embedded in the binary (`migrations/embed.go`), so the API itself never needs the `migrate` CLI.

## Architecture

### Dependency rule

```
cmd/api/main.go            composition root: the only place that wires concrete types
internal/http              router, middleware, handlers (transport)
internal/service           use cases; no HTTP types, no SQL
internal/store             PostgreSQL (pgx); implements the service interfaces
internal/ride | auth | smsqueue | staff | activity | bonus    domain: types, rules, sentinel errors; no HTTP, no SQL
```

Dependencies point inward: `http → service → domain ← store`. Keep it that way:

- **Domain packages are pure.** `ride` (trips, stops, bookings, seat math, status transitions), `auth` (OTP, phone format, JWT), and `smsqueue` (SMS job state machine) import neither `net/http` nor `pgx`. A rule that can be a pure function belongs there, with a unit test.
- **Interfaces are declared by the consumer.** Each service file starts with the store interface it needs (`TripStore`, `BookingStore`, `ProfileStore`, …); `push` and `jobs` do the same (`push.Store`, `push.Sender`, `jobs.Maintainer`). One concrete `store.AppDB` satisfies all of them. A new persistence need means a method on the consumer's interface plus an `AppDB` method, not a service importing `store`.
- **Handlers translate, nothing else.** Decode the body into an unexported request struct, build a `ride` input, call one service method, map the result with a `toX` function into a DTO. Request and response structs live next to their handlers (`internal/http/dto` and `internal/sms` are empty placeholders).
- **Services orchestrate.** They normalize input (`in.Normalize()`), reject malformed ids with `ride.ValidID` → `ride.ErrNotFound`, pass `s.now()` to the store, and re-read the resource after a mutation so every write returns the fresh state.

### Store

Despite what the spec says, almost nothing is sqlc. Only `db.go`, `models.go`, and `health.sql.go` are generated (from `db/queries/health.sql` and the `migrations/` schema); never edit those by hand. Everything else is hand-written SQL in `internal/store/*_db.go` as methods on `AppDB`, returning `ride`/`auth`/`smsqueue` types rather than row structs.

Invariants that need a lock are enforced inside store transactions (`db.inTx`), which call the pure `ride` functions under the lock and return `ride` sentinel errors. The rules, detailed in `docs/BOOKING_AND_SEAT_MANAGEMENT.md`:

- Seats are never a stored counter. Free seats per segment are computed from approved bookings (`ride.Fits`, `ride.SegmentLoad`); `trips.status = full` is derived in the same transaction.
- Lock order is fixed: trip row first (`lockTrip`), then booking (`lockBookingWithTrip`). Driver schedule checks lock `users` then `trips`. Any new seat-changing transaction must follow the same order.
- Repeating an already-applied decision or cancellation returns unchanged; keep new state changes idempotent the same way.
- Legal status changes are the transition tables in `internal/ride/ride.go`.

### Notifications and push

A state change inserts its inbox rows in the same transaction (`insertEvents`, deduplicated by `dedupe_key`). The inbox table doubles as the push outbox: `push.Dispatcher` claims unsent rows before sending (at-most-once: a crash loses a push, never repeats it), builds the text in the user's locale, and sends through FCM, deleting tokens FCM rejects. The sentences in `push/text.go` mirror the Flutter app's inbox strings (`note*` keys in its ARB files); change both together. The FCM client is hand-written on `net/http` (service-account JWT → OAuth token → HTTP v1 send); there is no Firebase SDK. Push is off unless `FCM_CREDENTIALS_FILE` is set (key kept in gitignored `./secrets/`).

News broadcasts (`internal/broadcast`, `service.Broadcasts`) reuse the same outbox: a run inserts one `news` row per recipient, whose text comes from the run (`broadcast_runs`) instead of `text.go`. The dispatcher claims booking and trip rows before news and sends news on the Android channel `yolugra_news`. One news per user per 72 h (`broadcast.FrequencyCap`); test sends do not count.

The app update policy (`internal/appversion`, `service.AppVersions`, table `app_versions`) is checked on every `/v1` request by `middleware.AppVersionGate` from the `X-App-Platform`/`X-App-Build` headers: a build below `min_build` gets `426 UPDATE_REQUIRED`. The policy is cached for 30 s per instance.

### Background jobs

`jobs.Reaper` is a generic ticker over anything with `Maintain(ctx) error`. `main.go` starts SMS lease reaping (`service.Gateway`, 15s), trip lifecycle and reminders (`service.Trips`, 1m), activity counts (1m), staff session cleanup (1h), the broadcast scheduler (`service.Broadcasts`, 30s) and push dispatch (`PUSH_INTERVAL`). A new periodic task implements `Maintain` and is started the same way.

### OTP and SMS gateway

The backend generates the OTP and the SMS text and queues a job; an Android phone polls `/gateway/v1/*` with its gateway key, claims jobs (`FOR UPDATE SKIP LOCKED`), reports `sending` before handing the text to the radio, then reports the result. A job whose send has started is never returned to the pending pool, so a phone crash cannot cause a second SMS. Gateways are created through `/admin/v1/gateways` (admin role).

A gateway's `operator_prefixes` is a hard filter, not a preference: `smsqueue.Eligible` lets a gateway claim only numbers whose national part starts with one of them, and an empty list means every number. With a single gateway keep it empty; the production gateway once had `{61,62,71}` and silently never sent to `+99365…` numbers (the job stays `pending`, and the log says `otp queued without a healthy sms gateway` even while the phone polls).

### Admin panel and staff

Every `/admin/v1/*` route sits behind `middleware.StaffAuth`, which accepts either the static `ADMIN_TOKEN` (emergency access; it also bootstraps the first accounts) or a staff session from `POST /admin/v1/auth/login` (IP-limited, 10 per 15 min). Roles live in `internal/staff`: moderators get the read pages, reports and bans; `middleware.RequireAdmin` guards gateways, SMS stats, account deletion, staff management and the audit log. Staff actions go through `handlers.AuditRecorder` into the audit log. The panel itself is `../admin_yolugra`, served by Caddy on `ADMIN_DOMAIN`.

`internal/activity` counts distinct users per local hour and day for analytics (`middleware.TrackActivity` on `/v1`). User ids of the current hour and day stay in memory only long enough to count each person once; only counts are persisted. Storing per-user activity would be new personal data and would require the site changes described under Conventions.

### Points programme

Drivers enrolled by staff earn 10 points per passenger (`internal/bonus`, `service.Bonuses`, `/admin/v1/bonus`, `/v1/me/bonus`). Points are given in `finishTrip`, the one place both the driver and the lifecycle job complete a trip through. An enrollment made by phone is bound to its account lazily by `linkBonusDrivers`, which every reader calls first. Payouts and voids lock the `bonus_drivers` row. Points wait as `pending` until they are confirmed: automatically when both locations of both people fit one ride (`Award.ConfirmsItself`, run by `confirmTripAwards` under the trip lock at completion and after each later location), else by staff. Only confirmed points are in the balance. Flags are computed on read from all awards of a driver (`bonus.Review`) and never change points. Participants of such trips send one location at the start and one at the end (`trip_checkins`); nothing is tracked in between. The driver taps a button; the passenger's app sends by itself when it is opened (`GET /v1/me/checkins`), prompted by the `trip_started` and `trip_completed` notices. No text shown to a passenger may mention points.

### Errors and localization

Failures are sentinel errors in the domain packages (`ride.ErrX`, plus `*ride.FieldError{Field, Reason}` for validation and `*ride.OverlapError`). Handlers map them to the envelope `{"error":{"code","message","field?","details?"}}`:

- `writeRideErr` (product API): table `rideErrors` in `handlers/ride_common.go`, message localized from `Accept-Language` through `internal/i18n` (tk default, ru, en).
- `writeErr` (auth, gateway, admin): English messages, `handlers/api.go`.

Adding a product error means: sentinel in `ride`, row in `rideErrors`, three translations in `i18n`, entry in `docs/API_DOCUMENTATION.md`. Clients switch on the code; codes are stable.

### Router and config

`server.NewRouter` mounts a route group only when its dependency in `Deps` is non-nil, which is how tests build partial routers. `/v1/*` sits behind `UserAuth` (JWT plus an active-user check) and a per-user rate limiter; the caller's id comes from `middleware.UserFrom(ctx)`.

`config.Config` is loaded with envconfig, validated in `validate()`, and implements `slog.LogValuer` so secrets never reach logs. A new variable goes into `config.go`, `validate()`, `.env.example`, and the README table.

## Conventions

- Stack is fixed: chi, pgx/v5, sqlc, golang-migrate, envconfig, slog, and the standard library. No ORM, no extra frameworks. Tests use only `testing` (the spec mentions testify and validator; the code deliberately uses neither).
- Time is injected: services and the dispatcher hold `now func() time.Time`, and store methods take `now` as a parameter. Do not call `time.Now()` inside business logic; tests replace the clock.
- Unit tests use in-memory fakes of the consumer interfaces (`memDB` in `service/flow_test.go`, `fakeStore`/`fakeSender` in `push`), not mocks of the database.
- Never log OTP codes, tokens, push tokens, message texts, or full phone numbers. Store errors go through `dbErr(op, err)`, which drops the PostgreSQL `Detail` because it can contain row values.
- Constructors are `NewX(store, cfg, logger)` and tolerate a nil logger. Every exported identifier has a doc comment; comments state the invariant or the reason (lock order, idempotency), not the mechanics.
- Lists return `{items, has_more}`; ids are UUID strings everywhere.
- Schema changes are a new numbered `up`/`down` pair in `migrations/`, with `docs/DATABASE_SCHEMA.md` updated; endpoint changes update `docs/API_DOCUMENTATION.md`.
- When the spec is ambiguous, take the simplest option and record it under "Assumptions" in the README.
- A deleted account is an empty `users` row with `deleted_at` set and `phone` NULL (see `store/account_db.go`). New queries that read `phone` must tolerate NULL, and queries that find a live user must filter `deleted_at IS NULL`. New tables holding personal data need a step in `eraseUserData`.
- The public site in `../website` (privacy policy, account deletion page) states what this backend collects, who sees it, how long it is kept, and what deletion removes. A change to any of that changes those pages too, in all three languages.

## Clean Architecture and Clean Code (strict)

These rules are binding for every change and extend "Dependency rule" above. New code must not add a violation;
code that is touched is brought in line. Existing violations are listed under "Known violations" and are fixed as
separate tasks.

### Layers

| Layer | Packages | May import | Never imports |
| --- | --- | --- | --- |
| Domain | `internal/ride`, `auth`, `smsqueue`, `staff`, `activity`, `broadcast`, `appversion`, `bonus` | stdlib, other domain packages | `net/http`, `pgx`, `chi`, `internal/store`, `internal/service`, `internal/http` |
| Use cases | `internal/service` (plus `push`, `jobs`) | domain, stdlib, `slog` | `net/http`, `pgx`, `chi`, `internal/store`, `internal/http` |
| Adapters | `internal/store` (pgx), `internal/http/...` (chi) | domain, the consumer interfaces they implement or call | each other: a handler never touches `store`, the store never touches `http` |
| Composition | `cmd/api/main.go` | everything | — |

- A domain package holds types, sentinel errors and pure rules: no I/O, no clock (time comes in as a
  parameter), no logging.
- **Interfaces belong to the consumer.** A service declares the store methods it needs; a handler declares the
  service methods it calls (`type broadcastService interface { Launch(ctx, id string) (broadcast.Broadcast,
  error); ... }`) and holds that interface, not `*service.X`. Only `main.go` and tests know concrete types.
- Handlers translate and nothing else: decode, call one use-case method, map the result with a `toX` function.
  No business decision, no loop over domain rules, no SQL, no direct `time.Now()`.
- The store returns domain types and domain sentinel errors; row structs and `pgconn` errors never leave it.

### Size and shape limits

| What | Limit |
| --- | --- |
| Non-test file | 500 lines |
| Function or method (SQL text included) | 60 lines |
| Nesting of `if`/`for`/`switch` | 3 levels |
| Parameters | 5; more become an input struct |
| Return values | 3, the last one `error` |

A long query is a package-level `const`; a long function is split into named steps (`lockTrip`,
`insertRun`). A file that serves two aggregates is split per aggregate (`trips_db.go` → search, write,
lifecycle).

### Clean code

- Names say what a thing is or does; packages are short singular nouns without stutter
  (`broadcast.Status`, not `broadcast.BroadcastStatus`); receivers are one or two letters.
- No magic numbers or strings: limits, durations and SQL status values the code compares are named constants in
  the owning domain package.
- Errors: domain sentinels and `*FieldError`; wrap with `%w` and the operation; the store uses `dbErr(op, err)`.
  Never `panic` outside `main`. A swallowed error is logged or commented with the reason.
- No package-level mutable state and no `init()` side effects; dependencies come through constructors
  `NewX(store, cfg, logger)`.
- Early returns, no `else` after `return`. No commented-out code. Comments state the reason or the invariant.
  Every exported identifier has a doc comment.
- No duplicated logic: the second copy of a rule moves into the domain package.

### Tests

Domain rules have table tests without a database. Every store change has an integration test
(`CARPOOL_TEST_DATABASE_URL`), every new route an e2e test in `internal/http`. A bug fix comes with a test that
fails without it. Fakes implement the consumer interfaces; no mocking framework.

### Checks before finishing

All must pass, and the grep checks must print nothing:

```bash
gofmt -l cmd internal
go vet ./...
go test ./...            # plus the integration run with CARPOOL_TEST_DATABASE_URL after store/migration changes
grep -lE '"(net/http|github.com/jackc/pgx|github.com/go-chi)|internal/(store|service|http)"' internal/{ride,auth,smsqueue,staff,activity,broadcast,appversion,bonus}/*.go | grep -v _test
grep -lE '"(net/http|github.com/jackc/pgx|github.com/go-chi)|internal/(store|http)"' internal/service/*.go | grep -v _test
grep -lE 'internal/store"|jackc/pgx' internal/http/handlers/*.go internal/http/middleware/*.go
find internal cmd -name '*.go' ! -name '*_test.go' | xargs wc -l | awk '$1>500 && $2!="total"'
for f in $(find internal cmd -name '*.go' ! -name '*_test.go'); do awk -v F=$f '/^func /{s=NR;n=$0} /^}/{if(s&&NR-s>60)print NR-s, F":"s; s=0}' $f; done
```

### Known violations

None as of 2026-11-30: every check above prints nothing. Keep it that way: a change that makes a check print
something is not finished.

Integration tests in `internal/store` and `internal/http` run at the same time on one database (`go test`
runs packages in parallel). A test whose side effects reach other tests' users (a broadcast run) takes the
shared lock in `internal/testdb`; a test that searches picks a random day, since trips of earlier runs pile up.

## Production

There is no staging and no local setup in use: work happens against production. `deploy/README.md` is the runbook (DNS, server setup, `deploy/.env`, FCM key, site and admin panel upload, gateway key, updates, backups).

- **Host.** Hostinger VPS, plan KVM 1, data centre Düsseldorf (Germany), hostname `srv2160550.hstgr.cloud`: 1 vCPU (AMD EPYC 9355P share), 4 GB RAM, 48 GB disk, Ubuntu 24.04 LTS. Paid until 2026-12-14 (check hPanel → VPS for the current date); the plan was bought for testing, with a later move to a server in Turkmenistan planned. CPU, not memory, is the limit, so the upgrade path is KVM 2 (2 vCPU) in hPanel. SSH `root@179.67.201.142` (the IP behind every domain; known_hosts has the IP) with the laptop's key. SSH from the user's network sometimes drops mid-transfer: retry, and keep long jobs under `nohup` on the server. Checkout of branch `notification` in `/opt/yolugra`; the compose stack in `deploy/` runs `caddy`, `api`, `postgres`. Caddy serves `api.yolugra.tech` (API), `yolugra.tech` (site from `deploy/site/`), `admin.yolugra.tech` (panel from `deploy/admin/`).
- **Deploy.** Push to `notification`, then on the server `cd /opt/yolugra && git pull && cd deploy && docker compose up -d --build`. Migrations run on start. Site: `go run . -strict` in `../website`, copy `public/` into `deploy/site/`. A `deploy/.env` change needs `docker compose up -d api`, which drops the gateway's heartbeat for a minute or two.
- **Secrets.** Production values live only in `/opt/yolugra/deploy/.env` and `/opt/yolugra/secrets/fcm.json` (owner uid 65532, the distroless user). The laptop `.env` keeps `PROD_ADMIN_TOKEN` and `PROD_GATEWAY_KEY`; its `API_KEY` line is an old local gateway key that production rejects.
- **Health.** `GET /readyz` → `{"status","database","sms_gateway_healthy"}`; the last is true only if a gateway heartbeated in the last 30 s. Database from the server: `docker exec yolugra-postgres-1 psql -U carpool -d carpool`.
- **Mobile build.** `flutter build apk --release --dart-define=API_BASE_URL=https://api.yolugra.tech` in `../yolugra` (add `--dart-define=WEBSITE_URL=https://yolugra.tech` to show the privacy and deletion links). Without `API_BASE_URL` the app points at `127.0.0.1:8081`, which looks like "the server is down".
- **Capacity** (stress test 2026-11-27, isolated copy on the same VPS): about 200 very active users (~215 req/s) at p95 130 ms, saturation near 240 req/s, no 5xx. Postgres CPU is the bottleneck, trip search the heaviest query; memory is not a concern. Races of 50 and 300 users for the last seat approved exactly one. To load-test again without touching real data, run a second `yolugra-api:latest` container on `yolugra_default` with its own `carpool_stress` database and secrets (no gateway, so no SMS), and remove both afterwards.

### When OTP SMS do not arrive

The API is usually fine; the gateway phone is not. Check in this order:

1. `/readyz`: `sms_gateway_healthy`.
2. `select status, created_at from sms_queue order by created_at desc limit 5`: `pending` with no gateway claim points at the prefix filter above or a silent phone; `failed`/`expired` at an old job.
3. `select last_heartbeat_at from sms_gateways`, and in `docker compose logs api` the last `/gateway/v1/pending` lines (status 401 means the key in the app is wrong).
4. The phone (TECNO, HiOS, reachable over `adb` when plugged in). Known causes: Wi-Fi off or dropped (the TMCELL SIM's mobile data cannot reach foreign IPs, so the gateway lives on Wi-Fi only); a VPN with a kill switch breaking DNS; HiOS `Hiber/sceneManager` freezing the app whenever another app is in front (see `adb logcat | grep freeze`), so do not use other apps on that phone; the API key field overwritten (re-enter `PROD_GATEWAY_KEY` in the app's settings).
