# Watchdog API Reference

Base URL: `https://watchdog-api.ares-studio.net/api/v1`

## Authentication

All API endpoints (except `/health`, `/metrics`, and CORS preflights) require a
Bearer API key:

```
Authorization: Bearer <api-key>
```

API keys have one of three scopes:
- `admin` — full access
- `read` — GET + SSE only
- `ingest` — ingest endpoint only

`?token=<key>` query-param auth is accepted **only** on `GET /ingest/{slug}` and
`GET /api/v1/incidents/{id}/ack?token=<token>`. All other endpoints return 401
if a query-param token is used (use Bearer instead).

Create the first admin key:
```bash
watchdog apikey create --scope admin --name me
```

## Error format

```json
{ "error": { "code": "not_found", "message": "target not found" } }
```

## Pagination

List endpoints support `?limit=N&cursor=<last_id>` for cursor-based pagination.

---

## Health

### `GET /health`

No auth required. Returns server status.

```json
{ "status": "ok", "version": "v0.1.42", "uptime_s": 3600.5, "db_ok": true }
```

---

## Check Types

### `GET /api/v1/check-types`

Returns JSON schemas for all registered check types.

---

## Owners

### `GET /api/v1/owners`
### `POST /api/v1/owners`

```json
{ "slug": "acme", "name": "Acme Corp", "kind": "customer", "meta": {} }
```

### `GET /api/v1/owners/{id|slug}`
### `PATCH /api/v1/owners/{id|slug}` — JSON merge patch
### `DELETE /api/v1/owners/{id|slug}`

---

## Targets

### `GET /api/v1/targets`

Query params: `owner`, `tag`, `type`, `state`, `parent`, `q`, `limit`, `cursor`

### `POST /api/v1/targets`

```json
{
  "slug": "site-eu-1",
  "name": "EU Site 1",
  "owner_id": 1,
  "type": "http",
  "config": { "url": "https://eu.example.com", "keyword": "OK" },
  "tags": ["critical", "env:prod"],
  "interval_s": 60,
  "timeout_s": 10,
  "fail_threshold": 2,
  "recover_threshold": 1
}
```

### `GET /api/v1/targets/{id|slug}`
### `PATCH /api/v1/targets/{id|slug}` — JSON merge patch
### `DELETE /api/v1/targets/{id|slug}`
### `POST /api/v1/targets/{id|slug}/check-now` — trigger immediate check
### `POST /api/v1/targets/{id|slug}/pause`
### `POST /api/v1/targets/{id|slug}/resume`

### `GET /api/v1/targets/{id}/samples?from=<RFC3339>&to=<RFC3339>`

### `GET /api/v1/targets/{id}/metrics?names=a,b&from=<RFC3339>&to=<RFC3339>&step=auto|raw|5m|1h`

`step=auto` picks raw/5m/1h based on the time range.

### `GET /api/v1/targets/{id}/uptime?windows=24h,7d,30d,90d`

---

## Summary & Tree

### `GET /api/v1/summary`

One-call dashboard home page payload. Returns state counts, open incidents, and per-owner rollup.

### `GET /api/v1/tree`

Owner → target → children hierarchy with current state.

---

## Rules

### `GET /api/v1/rules`
### `POST /api/v1/rules`

```json
{
  "name": "low battery",
  "selector": { "tags_all": ["site:lyon"], "types": ["heartbeat"] },
  "metric": "battery",
  "op": "<",
  "value": 15,
  "for": "10m",
  "severity": "warning",
  "notify": null,
  "enabled": true
}
```

Ops: `< <= > >= == != absent`

`notify`: `null` = follow target's `critical` tag; `true` = always notify; `false` = never notify.

### `GET /api/v1/rules/{id}`
### `PATCH /api/v1/rules/{id}` — JSON merge patch
### `DELETE /api/v1/rules/{id}`
### `POST /api/v1/rules/test` — dry-run against recent data

Evaluates a rule definition against stored metrics without creating incidents.
Returns `matched: [array of target slugs whose recent metrics trigger the rule]`.

```json
POST /api/v1/rules/test
{
  "selector": {"tags": ["env:prod"]},
  "metric": "battery",
  "op": "<",
  "value": 20,
  "window_s": 300
}
```

---

## Incidents

### `GET /api/v1/incidents?open=true&target=<id|slug>&from=<RFC3339>&to=<RFC3339>`
### `GET /api/v1/incidents/{id}`
### `POST /api/v1/incidents/{id}/ack`

Also accepts a one-time token: `POST /api/v1/incidents/{id}/ack?token=<token>`

---

## Maintenance

### `GET /api/v1/maintenance`
### `POST /api/v1/maintenance`

```json
{
  "selector": { "slugs": ["site-eu-1"], "tags_all": ["env:prod"] },
  "starts_at": "2025-01-15T22:00:00Z",
  "ends_at": "2025-01-16T02:00:00Z",
  "reason": "planned maintenance"
}
```

### `DELETE /api/v1/maintenance/{id}`

---

## API Keys

### `GET /api/v1/api-keys` (admin)
### `POST /api/v1/api-keys` (admin)

```json
{ "name": "dashboard", "scope": "read" }
```

The raw key is returned only once in the response.

### `DELETE /api/v1/api-keys/{id}` (admin)

---

## Server-Sent Events (SSE)

### `GET /api/v1/events/stream`

Streams events as SSE. Event types: `state_change`, `incident_open`, `incident_close`, `sample` (opt-in via `?samples=1`).

---

## Import / Export

### `GET /api/v1/export`

Returns full JSON of owners, targets, rules, and maintenance windows.

### `POST /api/v1/import`

Imports the same structure (IDs are ignored; new IDs are assigned).

---

## Ingest

### `POST /api/v1/ingest/{slug}`

Requires an `ingest`-scoped API key. See `docs/INGEST.md` for full details.

### `GET /api/v1/ingest/{slug}?token=<ingest-key>`

Simple ping for dumb devices.
