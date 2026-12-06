# Watchdog — Build Spec (v1)

Single Go binary that monitors Ares Studio infrastructure and customer setups, stores
history in an embedded SQLite DB, pushes alerts through ntfy, and exposes a permissive
REST API for a separate dashboard (uptime.ares-studio.net on Hetzner, built later).

No UI in this repo. API only.

## 1. Constraints

- Host: Oracle Cloud Always Free, **1 GB RAM, 1 vCPU**, Ubuntu, user `ubuntu`.
  Architecture unknown → build **linux/amd64 and linux/arm64**.
- Steady-state RSS target **< 60 MB**. Set `GOMEMLIMIT` (default 150MiB) via systemd.
- `CGO_ENABLED=0`. SQLite via `modernc.org/sqlite` (pure Go).
- Go ≥ 1.23, stdlib `net/http` router (1.22 pattern mux). Keep deps minimal:
  `modernc.org/sqlite`, `github.com/go-sql-driver/mysql`, `github.com/prometheus-community/pro-bing`,
  `gopkg.in/yaml.v3`. Anything else needs a reason.
- Everything that changes often (targets, rules, owners, maintenance windows, API keys)
  lives in the **DB and is managed through the API**, not in config or code.

## 2. Layout

```
cmd/watchdog/main.go        subcommands: serve | keepalive | migrate | apikey create | version
internal/config             YAML file config (small, static)
internal/store              SQLite schema, migrations, single writer goroutine, retention/rollups
internal/checks             Checker interface + one file per type, registry
internal/scheduler          heap-based scheduler, bounded worker pool, jitter
internal/engine             state machine, rules evaluation, incidents, suppression, routing
internal/notify             Notifier interface + ntfy implementation
internal/api                REST + SSE, auth, JSON helpers
internal/keepalive          Oracle idle-reclaim CPU keeper ("pi")
deploy/                     install.sh, systemd units, updater, Caddyfile, ntfy server.yml
docs/                       SPEC.md, API.md, INGEST.md (tablet/APK guide), openapi.yaml
.github/workflows/          release.yml
```

## 3. Static config (`/etc/watchdog/config.yaml`)

```yaml
listen: 127.0.0.1:8080          # Caddy terminates TLS in front
db_path: /var/lib/watchdog/watchdog.db
public_dashboard_url: https://uptime.ares-studio.net
workers: 32
cors_origins: ["https://uptime.ares-studio.net"]
retention: { raw: 168h, rollup_5m: 2160h, rollup_1h: 17520h }
ntfy:
  url: https://ntfy.ares-studio.net
  topic: watchdog-<random>
  token: tk_xxx
  reminder_every: 1h            # re-notify while a critical incident stays open
defaults: { interval: 60s, timeout: 10s, fail_threshold: 2, recover_threshold: 1 }
```
Env overrides for secrets (`WATCHDOG_NTFY_TOKEN`, etc.). Provide `deploy/config.example.yaml`.

## 4. Data model

- **owners**: `id, slug, name, kind (internal|customer), meta JSON`. Seed `internal`.
- **targets**: `id, slug (unique), name, owner_id, type, parent_id NULL, tags JSON array,
  interval_s, timeout_s, fail_threshold, recover_threshold, enabled, config JSON,
  state (unknown|up|degraded|down|paused), state_since, last_check_at, last_result JSON,
  info JSON (latest non-numeric facts: cert issuer, server version, ip…), created_at, updated_at`.
  - `config` is **free-form JSON validated by the check type**, never a column per field.
  - Tag `critical` = notify. Any other tags are free (`site:lyon`, `env:prod`…).
- **samples** (raw): `target_id, ts, status (0 down,1 up,2 degraded), latency_ms, error TEXT NULL`.
- **metric_names**: `id, name` dictionary.
- **metrics** (raw): `target_id, ts, name_id, value REAL`. Every numeric fact a check
  produces is a metric. Any name is accepted.
- **rollups_5m / rollups_1h**: `target_id, bucket_ts, name_id, min, max, avg, count`
  plus uptime counts (`up_count, total_count`) using a reserved name `_uptime`.
- **rules**: see §6.
- **incidents**: `id, target_id, rule_id NULL, kind (down|threshold|heartbeat_missed|cert),
  severity (warning|critical), opened_at, closed_at NULL, ack_at NULL, ack_by, message,
  notified BOOL, suppressed_by_target_id NULL, last_notified_at`.
- **maintenance**: `id, selector JSON, starts_at, ends_at, reason` — suppresses notifications only.
- **api_keys**: `id, name, hash (sha256), scope (admin|read|ingest), target_id NULL
  (ingest keys may be bound to one heartbeat target), created_at, last_used_at`.
- **events**: append-only audit of state changes / config changes (also feeds SSE).

Migrations: embedded, numbered SQL files, applied at startup. WAL mode, `busy_timeout`,
one writer goroutine receiving batched writes over a channel (flush every 1s or 500 rows).

## 5. Check types — collect as much as possible

Each implements:
```go
type Checker interface {
  Type() string
  Schema() json.RawMessage          // JSON schema of config, served at /api/v1/check-types
  Validate(cfg json.RawMessage) error
  Check(ctx context.Context, t Target) Result
}
type Result struct {
  Status   Status             // up | degraded | down
  Latency  time.Duration
  Error    string
  Metrics  map[string]float64 // any names
  Info     map[string]any     // non-numeric facts
}
```

| type | config | metrics (minimum) | info |
|---|---|---|---|
| `http` | url, method, headers, body, expect_status (list/ranges), keyword, keyword_absent, json_path + expect, follow_redirects, max_redirects, insecure_skip_verify, degraded_latency_ms | `latency_ms, dns_ms, connect_ms, tls_ms, ttfb_ms, transfer_ms, status_code, body_bytes, redirects, cert_days_left` (via httptrace) | `ip, http_version, cert_issuer, cert_subject, cert_not_after, final_url, server header` |
| `tcp` | host, port, send, expect | `latency_ms, connect_ms, dns_ms` | `ip` |
| `ping` | host, count (default 5), interval | `rtt_min_ms, rtt_avg_ms, rtt_max_ms, jitter_ms, loss_pct` | `ip` — needs `CAP_NET_RAW` (installer runs `setcap`) |
| `tls` | host, port, sni, starttls (smtp/imap/none) | `cert_days_left, handshake_ms, chain_len` | `issuer, subject, sans, not_after, tls_version, cipher, hostname_ok, chain_ok` |
| `dns` | name, record_type, resolver, expect (list) | `resolve_ms, answer_count` | `answers` |
| `mysql` | dsn (or host/port/user/password/db), query (optional), expect | `connect_ms, ping_ms, query_ms, threads_connected, threads_running, max_connections, conn_usage_pct, uptime_s, slow_queries, questions_per_s (delta), replica_lag_s (if replica)` | `version, read_only` |
| `pterodactyl` | panel_url, client_api_key, application_api_key (optional), servers ("all" or ids) | panel `latency_ms`; per server child metrics: `cpu_pct, mem_bytes, mem_limit_bytes, disk_bytes, net_rx_bytes, net_tx_bytes, uptime_s, state (1 running/0 other)`; nodes: wings reachable | panel version; server states |
| `heartbeat` | expected_interval_s, grace_s | whatever the device sends | whatever the device sends |

Pterodactyl: the panel target auto-creates/updates child targets (type `pterodactyl_server`,
`parent_id` = panel target, slug `ptero-<identifier>`) on each run; children inherit
the parent's tags unless set explicitly. A server that is `offline`/`stopping` → down.

Any check: if `degraded_latency_ms` is set and exceeded → degraded instead of up.
Default rule: a cert under 14 days opens a warning, under 3 days critical.

### Heartbeat / ingest (tablets, APK, printers, anything)

- `POST /api/v1/ingest/{slug}` with an ingest key (`Authorization: Bearer`).
  Body (all optional):
  ```json
  { "status": "up", "metrics": {"battery": 81, "wifi_rssi": -61},
    "info": {"app_version": "2.3.1"},
    "components": { "printer-kitchen": {"status": "down", "metrics": {"paper": 0}, "info": {"error":"paper_out"}} } }
  ```
- `components` keys are **child target slugs** under that heartbeat target; unknown ones
  are auto-created as type `heartbeat_component`, `parent_id` = the reporting target, and
  inherit owner/tags. This is how a tablet reports its printer.
- No report within `expected_interval_s + grace_s` → down (`heartbeat_missed`). Components
  are marked unknown (not down) when their parent is missing, and their alerts are suppressed.
- Also accept `GET /api/v1/ingest/{slug}?token=...` (simple ping) for dumb devices.
- Rate limit per key (e.g. 1 req/2s), body cap 64 KB.

## 6. Rules engine

Rules are rows; the API takes free JSON:
```json
{ "name": "low battery",
  "selector": {"target_ids": [], "slugs": [], "tags_all": ["site:lyon"], "types": ["heartbeat"], "owners": ["acme"]},
  "metric": "battery", "op": "<", "value": 15,
  "for": "10m",            // or "samples": 3
  "severity": "warning",   // warning | critical
  "notify": null,          // null = follow target's critical tag; true/false = force
  "enabled": true }
```
- ops: `< <= > >= == != absent` (absent = metric not reported for `for`).
- Built-in rules (always on): state down → incident `down`; cert days (see §5).
- Rule hits are evaluated after each result; the incident opens when the condition has held
  for `for`/`samples` and closes when it clears (with hysteresis = same `for`).

### State machine
- `fail_threshold` consecutive failures → down. On first failure, recheck sooner
  (after min(interval, 10s)) so a down is confirmed quickly.
- `recover_threshold` consecutive successes → up.
- Flap detection: >N state changes in 15 min → stays `degraded` with `flapping` info, one notification.

### Routing / notification
- **Every** incident is stored and visible through the API.
- **Notify** only if: (target has tag `critical` OR rule.notify == true) AND rule.notify != false
  AND not inside a maintenance window AND not suppressed.
- **Dependency suppression**: if any ancestor (`parent_id` chain) is down or missing a heartbeat,
  the child's incident gets `suppressed_by_target_id` and no notification.
- Recovery message for every notified incident. Reminder every `ntfy.reminder_every` while open and not acked.
- `POST /api/v1/incidents/{id}/ack` stops reminders.

## 7. ntfy

`Notifier` interface (`Send(ctx, Notification) error`) so email/Discord can be added later.
ntfy implementation: JSON publish to `ntfy.url`, with Bearer token.
- critical down: priority 5, tags `rotating_light`
- warning: priority 4, tags `warning`
- recovery: priority 3, tags `white_check_mark`
- `click` = `{public_dashboard_url}/targets/{slug}`; action button "Ack" → `http` action
  calling `POST {api}/api/v1/incidents/{id}/ack?token=<single-use ack token>`.
- Title like `DOWN · ptero-eu-1 (internal)`, body with the error, duration and key metrics.
- Retries with backoff; failures go to the log + `events`, never crash.
- Self-hosted ntfy on the same box (deploy/ntfy/server.yml): `base-url https://ntfy.ares-studio.net`,
  `upstream-base-url https://ntfy.sh` (required for iOS push), `auth-default-access deny-all`,
  cache in `/var/cache/ntfy`, behind Caddy.

## 8. API (`/api/v1`, JSON, Bearer API keys)

Scopes: `admin` (all), `read` (GET + SSE, for the dashboard), `ingest` (ingest only).
Bootstrap: `watchdog apikey create --scope admin --name me` prints a key once.

Make the API **permissive**: unknown fields go into `config`/`meta` instead of being rejected where it
makes sense; PATCH does a JSON merge; list endpoints filter by `owner, tag, type, state, parent, q`.

- `GET /health` (no auth): `{status, version, uptime_s, db_ok, last_tick}`
- `GET /metrics` (no auth, localhost only): Prometheus text for the watchdog itself
- `GET /api/v1/check-types` → types and their config JSON schemas
- `owners`: `GET, POST /owners`, `GET, PATCH, DELETE /owners/{id}`
- `targets`: `GET, POST /targets`, `GET, PATCH, DELETE /targets/{id|slug}`,
  `POST /targets/{id}/check-now`, `POST /targets/{id}/pause`, `POST /targets/{id}/resume`
- `GET /targets/{id}/samples?from&to`
- `GET /targets/{id}/metrics?names=a,b&from&to&step=auto|raw|5m|1h` (picks raw/rollup automatically)
- `GET /targets/{id}/uptime?windows=24h,7d,30d,90d`
- `GET /summary` → counts by state, open incidents, per-owner rollup (one call for the dashboard home page)
- `GET /tree` → the owner → target → children hierarchy with current state
- `rules`: CRUD; `POST /rules/test` (dry-run a rule against recent data)
- `incidents`: `GET ?open=true&target=&from&to`, `GET /{id}`, `POST /{id}/ack`
- `maintenance`: CRUD
- `api-keys`: CRUD (admin), secret shown only once
- `GET /events/stream` (SSE): `state_change, incident_open, incident_close, sample` (sample opt-in via `?samples=1`)
- `POST /import`, `GET /export`: full JSON of owners/targets/rules/maintenance (backup and bulk edit)
- Errors: `{"error": {"code": "...", "message": "..."}}`. Pagination: `?limit&cursor`.

Write `docs/API.md` plus `docs/openapi.yaml`. Write `docs/INGEST.md` for the APK team with curl
and Kotlin (OkHttp + WorkManager every 60s) examples, including printer components.

## 9. Retention

Hourly job: roll raw data into 5m buckets, 5m into 1h, delete beyond the configured retention,
`PRAGMA incremental_vacuum` (enable `auto_vacuum=INCREMENTAL` at creation). Keep closed incidents 1 year.

## 10. Keepalive ("pi") — Oracle idle-reclaim guard

Oracle reclaims Always Free instances whose 95th-percentile CPU is < 20% over 7 days.
`watchdog keepalive` is a separate process (its own systemd unit, `Nice=19`, `CPUWeight=1`,
`MemoryMax=20M`) that computes digits of pi (spigot / BBP) in a duty-cycle loop:
- reads total CPU usage from `/proc/stat` each second (including steal)
- keeps whole-system usage around `target_pct` (default 25, flag/env configurable) by
  sleeping/working in ~100 ms slices; if the real load is above the target it does nothing
- logs a one-line status every 10 minutes (digits computed, avg CPU)

## 11. Deploy & auto-update

`deploy/install.sh` (idempotent, run with sudo on the box):
- detects arch (`uname -m` → amd64/arm64), downloads the latest release (supports `GITHUB_TOKEN` for a private repo)
- creates the `watchdog` system user, `/etc/watchdog`, `/var/lib/watchdog`, `/opt/watchdog/{current,previous}`
- `setcap cap_net_raw+ep` on the binary
- installs systemd units: `watchdog.service`, `watchdog-keepalive.service`,
  `watchdog-update.service` + `watchdog-update.timer` (every 5 min)
- installs Caddy + ntfy (official apt repos) and drops `deploy/Caddyfile`, `deploy/ntfy/server.yml`
- opens 80/443 in iptables (Oracle Ubuntu images ship a REJECT rule; insert before it and persist
  with `netfilter-persistent`) and prints a reminder to open them in the OCI security list as well

`deploy/update.sh` (run by the timer):
1. query the latest GitHub release; compare with `/opt/watchdog/current/VERSION`
2. download the binary + `SHA256SUMS`, verify
3. move current → previous, install the new one, setcap, `systemctl restart watchdog`
4. poll `/health` for 30s; if it fails → restore previous, restart, notify ntfy "update rolled back"
5. on success, notify ntfy at priority 2 "updated to vX" (quiet)
Uses a lock file; logs to the journal.

`.github/workflows/release.yml` on push to `main`:
`gofmt` check, `go vet`, `go test ./...`, build amd64 + arm64 (`-trimpath -ldflags "-s -w -X main.version=v0.1.<run_number>-<shortsha>"`),
generate `SHA256SUMS`, create the GitHub release `v0.1.<run_number>` with the assets. A failing test = no release = servers don't update.

Caddyfile (domains to be confirmed, placeholders are fine):
```
watchdog-api.ares-studio.net { reverse_proxy 127.0.0.1:8080 }
ntfy.ares-studio.net        { reverse_proxy 127.0.0.1:2586 }
```

## 12. Testing

- Unit: state machine (thresholds, flapping), rule evaluation (`for`, samples, absent), dependency
  suppression, routing matrix (critical tag × rule.notify × maintenance), rollups and retention, auth scopes.
- Integration: start the server against a temp DB, create targets via the API pointed at `httptest`
  servers, drive them up/down, assert incidents and a fake notifier's received messages.
- Every check type has a test with a local fake (httptest, net.Listen, a fake DNS server where practical).
  MySQL and Pterodactyl: a test with an interface fake; no real network in tests.
- `go test -race ./...` must pass.

## 13. Out of scope for v1

UI, email notifier, multi-node / distributed probing, SNMP (add later as a check type if printers need it).
