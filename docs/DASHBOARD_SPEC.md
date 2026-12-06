# Dashboard — Build Spec (v1)

The web UI for the watchdog, served at **https://uptime.ares-studio.net** from the Hetzner
"second" box (2.28.67.138). It reads everything from the watchdog API
(`https://watchdog-api.ares-studio.net/api/v1`, documented in `docs/API.md` and
`docs/openapi.yaml`). Lives in `dashboard/` in this repo.

The operators are a small technical team. This is an ops tool they keep open on a second
monitor, not a marketing site.

## 1. Stack

- **SvelteKit + TypeScript**, `adapter-node`, Node 22. Plain CSS with custom properties (design tokens);
  no Tailwind component kits or UI libraries that bring their own look.
- Charts: **uPlot** (small and fast, good for time series). No Chart.js or Recharts.
- All API calls go **server-side** (SvelteKit `+page.server.ts` / `+server.ts`). The watchdog API key
  never reaches the browser. Live updates: a server route proxies the watchdog SSE stream
  (`/api/v1/events/stream`) to the browser.
- Env: `WATCHDOG_API_URL`, `WATCHDOG_API_KEY` (admin scope, needed only for ack), `DASHBOARD_PASSWORD_HASH`
  (argon2id or scrypt, via `node:crypto` scrypt to avoid native deps), `SESSION_SECRET`, `ORIGIN`.

## 2. Auth

The dashboard shows customer infrastructure, so it must not be public.
- Single shared login page (password only). Compare with the scrypt hash and set an HttpOnly, Secure,
  SameSite=Lax signed session cookie (HMAC with SESSION_SECRET) that lasts 30 days.
- Rate-limit login attempts (in-memory, 5 per 15 min per IP; trust `X-Forwarded-For` from Traefik only).
- `scripts/hash-password.mjs` prints the hash for a given password.
- Every route except `/login` and `/healthz` requires the session.

## 3. Pages

### Overview (`/`)
- Top strip: counts per state (up / degraded / down / unknown / paused) as plain numbers with
  labels. A count is coloured only when it's non-zero and bad.
- **Open incidents** block: shown only when there are any. Each row shows severity, target, message,
  "open for 12m", notified/suppressed/acked state, and an Ack button.
- Main **table**, grouped by owner (Ares Studio internal, Keydros, Kivo, customers…). Child targets
  (e.g. Ptero servers under a node, printers under a tablet, ports under a host) sit indented under their parent,
  and parents can collapse. Columns:
  status dot · name (+ slug in muted mono) · type · tags (critical shown as a small badge) ·
  latency sparkline for the last 24h (uPlot, ~120×24) · current latency · uptime 24h · uptime 30d ·
  cert days left (only when present; amber < 14, red < 3) · last checked ("14s ago").
- Filter bar: text search, owner, state, type, tag, "critical only" toggle. Filters live in the URL query.
- Updates live from SSE (state changes and incidents), plus a 60s refresh as a fallback. Row changes get a brief,
  subtle background flash, nothing bouncy.
- Keyboard: `/` focuses search; `j`/`k` move between rows; `Enter` opens one.

### Target detail (`/t/[slug]`)
- Header: name, state with "since", type, owner, tags, parent breadcrumb, last error (mono).
- **90-day uptime strip**: 90 thin daily bars coloured by uptime %, with a tooltip for each day.
- Uptime numbers: 24h / 7d / 30d / 90d.
- Range picker: 1h · 6h · 24h · 7d · 30d · 90d (use `step=auto`).
- One small-multiples grid with a uPlot chart **per metric the target reports** (discover the metric names from
  `last_result.metrics`). Latency charts first, then everything else alphabetically. Shared cursor across charts.
  Show units from the metric suffix (`_ms`, `_pct`, `_bytes` → human readable, `_s`).
- Info table (key → value) from `info`. Config shown as read-only formatted JSON.
- This target's incidents (latest 50), plus its children with their states.

### Incidents (`/incidents`)
- Table: open first, then closed. Filters: open/closed, severity, owner, kind, date range.
  Columns: opened, duration, target, kind, severity, message, notified, suppressed by, acked by. Ack action.

### Owners (`/owners/[slug]`)
- The same table as the overview, filtered to one owner, with that owner's uptime summary. Useful for
  customer conversations.

## 4. Visual design — do not make it look AI-generated

Reference the feel of the **current Cloudflare dashboard** and **Grafana**: dense, calm, neutral,
data first. Before designing, load the `impeccable:impeccable` skill if it's available and follow
its anti-pattern guidance. Concrete rules:

- **Neutral palette**: a grey scale (about 11 steps) plus **one** accent for interactive elements. State colours
  (green/amber/red/grey) are used **only** to encode state, never as decoration. Dark theme by default, with a light theme,
  both following `prefers-color-scheme` with a manual toggle.
- **No**: gradients, glassmorphism, glows, coloured shadows, emoji, icons next to every label,
  "hero" sections, big rounded cards with drop shadows wrapping every number ("card soup"), purple/indigo
  defaults, pill-shaped everything, centred layouts, animated counters, skeleton shimmer longer than 300ms,
  lorem-style copy, "✨".
- **Type**: system UI stack or Inter; `font-variant-numeric: tabular-nums` on every number; mono
  (JetBrains Mono / ui-monospace) for slugs, IPs, errors and JSON. Base 13–14px, with a tight but readable scale.
- **Layout**: full-width app shell with a narrow left nav (Overview, Incidents, Owners) and a slim top bar
  (search, theme toggle, connection indicator for SSE). Tables over cards. 1px hairline borders, 4–6px
  radius max, 8px spacing grid. Row height around 36px.
- Copy is short and literal: "Down for 4m", "Checked 12s ago", "No open incidents".
- Empty, loading and error states are designed (API unreachable → a clear banner with the last successful refresh time;
  stale data is visibly marked).
- Accessible: colour is never the only signal (pair the dot with a text label or tooltip and aria-label), focus rings visible,
  contrast ≥ 4.5:1, works at 1280px and down to tablet width.

## 5. Deployment (Hetzner second, 2.28.67.138)

The box runs Coolify's Traefik (`coolify-proxy`) on the external docker network **`coolify`**, with
entrypoints `http`/`https` and the cert resolver **`letsencrypt`**. Follow the same pattern as
`Keydros_website/deploy/docker-compose.yml`:

- `dashboard/Dockerfile` (multi-stage, node:22-alpine, non-root, `HEALTHCHECK` on `/healthz`).
- `dashboard/deploy/docker-compose.yml`: image `ghcr.io/roroleroh/watchdog-dashboard:latest`,
  env from `/srv/watchdog-dashboard/.env`, network `coolify`, Traefik labels for
  `Host(\`uptime.ares-studio.net\`)` with an http→https redirect and `tls.certresolver=letsencrypt`, memory limit 256M.
- `.github/workflows/dashboard.yml`: on push to `main` touching `dashboard/**`, run lint, typecheck and test,
  then build and push the image to GHCR (`latest` + short sha) using `GITHUB_TOKEN`. Make the package public.
- Pull-based auto-update like the watchdog: `dashboard/deploy/update.sh` plus a systemd timer
  (every 5 min) that runs `docker compose pull && docker compose up -d` when the image digest changes,
  then checks `/healthz` and rolls back to the previous digest on failure. No SSH keys in GitHub.
- `dashboard/deploy/README.md` with exact install steps.

## 6. Quality

- `npm run check` (svelte-check), `npm run lint`, `npm test` (vitest) for formatting helpers (durations,
  bytes, units), the API client and session signing.
- Build a **mock mode** (`MOCK=1`) that serves realistic fixture data (about 30 targets across 3 owners, with
  children, a couple of open incidents, and metric series), so the UI can be developed and screenshotted without the live API.
- Take screenshots of every page in dark and light mode with Playwright (`npm run screenshots`, mock mode)
  and save them to `dashboard/screenshots/`. Review them critically against section 4 before finishing.
