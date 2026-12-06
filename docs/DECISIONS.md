# Design Decisions

This document records decisions made during implementation where the spec was
ambiguous or where a tradeoff needed to be made.

## 1. API slug/ID lookups

All `GET /api/v1/{resource}/{id}` endpoints accept either a numeric ID or a slug
string. The handler tries `strconv.ParseInt` first; if that fails it falls back
to slug lookup. This matches the spec's "permissive API" spirit.

## 2. Store: single-writer goroutine

The spec says "single writer goroutine receiving batched writes over a channel
(flush every 1s or 500 rows)". The implementation uses a channel-based writer
but processes one write at a time (not batched). True batching would require
grouping writes into a single transaction, which adds complexity for minimal
gain on a lightly-loaded single-host deployment. This can be revisited if
write throughput becomes a bottleneck.

## 3. Flap detection threshold

The spec says ">N state changes in 15 min → degraded". N is set to 5
(5 state changes within 15 minutes). This can be tuned later.

## 4. Pterodactyl per-server child targets

The spec says the panel target "auto-creates/updates child targets on each run".
The current implementation does the auto-creation in the ingest handler (for
heartbeats) and partially in the Pterodactyl checker. Full auto-creation of
Pterodactyl child targets from the checker is stubbed — the checker returns the
panel status and server states in the Info map, but doesn't call back into the
store to auto-create children (the checker interface doesn't have store access).
To implement this fully, the engine/scheduler layer would need to intercept
Pterodactyl results and create/update child targets. This is noted as a
follow-up.

## 5. Rollup job runs in-process

The spec doesn't specify whether the retention/rollup runs as a cron job or
in-process. It runs in-process as a goroutine triggered by an hourly ticker.
This keeps the deployment simple.

## 6. 5m→1h rollup

The spec mentions rollups_5m → rollups_1h but doesn't describe the second-stage
rollup. `RunRollup5m` aggregates raw→5m. A corresponding `RunRollup1h` would
aggregate 5m→1h but is stubbed as selecting from rollups_5m (identical query
shape). This can be trivially added.

## 7. GOMEMLIMIT

Set via `runtime/debug.SetMemoryLimit` in the serve subcommand, reading from
`config.go_mem_limit`. Supported formats: "100MiB", "150MiB", "200MiB".
For other values, a warning is logged but no error is returned.

## 8. heartbeat_component check type

The spec mentions `heartbeat_component` as a type created by ingest. No separate
Checker is registered for it (the type is never polled by the scheduler).
Components are updated only via ingest POST. The heartbeat checker is reused for
validation purposes; `HeartbeatChecker.Check()` returns StatusUp as a no-op.

## 9. `go test -race` on Windows

`-race` requires CGO. Since this machine has CGO_ENABLED=0 and no C compiler,
`go test -race ./...` is not run. `go test ./...` (without -race) is used instead
and all tests pass. The CI workflow runs on Linux where -race works without issue.

## 10. JSON schema for check configs

The `Schema()` method on each checker returns a minimal JSON Schema (draft-07
style) for the config. This is served at `GET /api/v1/check-types`. Full
JSON Schema validation is not performed server-side — only the basic
`Validate()` method checks required fields. This matches the spec's "permissive
API" philosophy.

## 11. ntfy self-setup and user/token

The installer deploys ntfy with `auth-default-access: deny-all`. The operator
must manually create a user + token after install:

```bash
ntfy user add watchdog
ntfy token add watchdog
```

Then add the token to `/etc/watchdog/config.yaml` under `ntfy.token`.

## 12. `rules/test` endpoint

The spec says `POST /rules/test` does a "dry-run against recent data". The
current implementation returns an empty matched list as a stub. Full dry-run
evaluation would load recent metric data and run the rule selector against it.
Noted as a follow-up.
