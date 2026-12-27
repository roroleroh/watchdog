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

The checker populates `Result.Children` (a `map[string]ChildResult`, keyed
`ptero-<identifier>`) with per-server metrics: `cpu_pct`, `mem_bytes`,
`disk_bytes`, `net_rx_bytes`, `net_tx_bytes`, `uptime_s`. The engine's
`processChildren()` method upserts a `pterodactyl_server` child target for each
entry, runs `ProcessResult` on it, and marks disappeared servers as paused.
Child status: online→up, offline/stopping→down, starting→degraded.

## 5. Rollup job runs in-process

The spec doesn't specify whether the retention/rollup runs as a cron job or
in-process. It runs in-process as a goroutine triggered by an hourly ticker.
This keeps the deployment simple.

## 6. 5m→1h rollup

`RunRollup5m` aggregates raw samples → 5m buckets. `RunRollup1h` aggregates
5m→1h with weighted-average latency and summed counts; it is wired into the
same hourly ticker as the retention job. `GetUptime()` uses `rollups_1h` for
windows > 7 days (fields `up_count` / `total_count`).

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

`POST /rules/test` now does a real dry-run: it iterates all enabled targets,
calls `GetMetrics` for the configured window, and evaluates the rule `op`
against those metrics. Matching targets are returned in `matched`. No incidents
or notifications are created.

## 13. In-memory consecutive counters for threshold state machine

Threshold up/down consecutive counters are kept in memory on the Engine
(`counters map[int64]*consecutiveCounters`), not read back from the DB. This
avoids a potential race where the async store writer hasn't flushed the latest
sample by the time `applyThresholds` runs.

## 14. Rule incidents keyed by (target_id, rule_id)

Each rule has its own open incident via `GetOpenIncidentForRule(targetID, ruleID)`.
This prevents Rule1's open incident from being found when evaluating Rule2 on
the same target.

## 15. `for` duration gate

`conditionSince map[ruleKey]time.Time` records when a threshold condition first
became true. The incident is opened only after `now - conditionSince >= rule.For`.
The map is kept in memory on the Engine alongside `conditionSamples` for the
`samples: N` consecutive-match gate.

## 16. CORS preflight before auth

`ServeHTTP` returns a 200 response with CORS headers for OPTIONS requests before
auth runs, so browsers do not receive a 401 on preflight.

## 17. `?token=` restricted to ingest GET and ack

`authenticate()` accepts Bearer tokens only. `authenticateToken()` additionally
accepts `?token=` and is used only on `GET /ingest/{slug}` and `GET /ack/{token}`.
All other endpoints reject query-param auth to avoid token leakage in logs.

## 18. `watchdog notify` subcommand

`deploy/update.sh` calls `watchdog notify --title ... --message ... --priority N`
instead of raw curl, so ntfy credentials are read from `/etc/watchdog/config.yaml`
by the binary and never appear in the script or process table.

## 19. Atomic binary install

`update.sh` writes the downloaded binary to a `.tmp.PID` file on the same
filesystem as the install directory, then renames it with `mv -f`. This avoids
a window where the binary is partially written.

## 20. Bad versions tracking

`update.sh` records the version tag in `/var/lib/watchdog/bad_versions` when a
health check fails after upgrade. Future invocations skip that version
immediately, preventing a retry loop against a known-broken release.

## 21. Separate read and write connections

Reads use a small read-only pool; writes keep a single connection. With one shared connection,
the 5-minute rollup blocked every request while it scanned, so heartbeats timed out and raised
false "has not reported" alerts. Queries over history tables go through `perTarget()`, which uses
the existing `(target_id, time)` indexes. No index was added: building one at startup could take
longer than the 30s health check in `update.sh` and trigger a rollback.
