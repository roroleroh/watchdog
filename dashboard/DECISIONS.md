# Design & Architecture Decisions

## Stack

**SvelteKit + adapter-node** — SSR with a plain Node.js server output.
Keeps the API key server-side and matches the existing Go/Docker deployment model.
No edge runtime was considered; the VPS is in the same datacenter as the watchdog instance.

**TypeScript strict mode** — catches null/undefined at compile time.
Avoids runtime surprises on API responses that may omit optional fields.

**No CSS framework (no Tailwind, no Bootstrap)** — a hand-rolled 11-step greyscale and
one accent colour gives full control over the dense, ops-first aesthetic.
Tailwind would have been faster but would have added ~100 KB of utility classes and made
it harder to enforce the strict 8px grid and 36px row height specified in the design system.

## Auth

**Single shared password + scrypt hash** — appropriate for an internal ops tool.
Multi-user RBAC was explicitly out of scope.

**scrypt over bcrypt/argon2** — available as `node:crypto.scrypt` with no native addons,
which keeps the Docker image small and the CI pipeline simple.
Default N=32768 provides ~100ms hash time on a modern server; CI overrides to N=1024 via
`SCRYPT_N` env var to keep tests fast.

**HMAC-SHA256 session cookie** — no external session store needed.
30-day expiry. `HttpOnly`, `SameSite=Lax`, `Secure` in production.

**Rate limiting in-memory (5/15 min/IP)** — intentionally simple.
A single-process Node server behind Traefik is the deployment model.
Redis was rejected: adds an external dependency for a feature that just needs
brute-force protection; the threshold is high enough for real use but low enough
to slow down attackers.

## Charts

**uPlot** over Chart.js or Recharts — uPlot is 40 KB (Chart.js is ~220 KB) and renders
time-series data faster by operating directly on typed arrays.
It's loaded via dynamic `import()` on the client so the SSR bundle is not affected.

## Mock mode

**`MOCK=1` env flag** — a single boolean gate that swaps all `api.*` calls for in-memory
fixtures. Fictional company names, `example.com`/`example.net` domains, RFC 5737 TEST-NET
IPs (`192.0.2.x`, `198.51.100.x`). No real infrastructure data committed.

## SSE proxy

The dashboard proxies `GET /api/events` → watchdog SSE stream.
This keeps the browser from ever holding the API key; the server holds the connection.
In mock mode a keep-alive heartbeat is sent instead (no real watchdog instance needed).

## CI/CD

**GHCR over Docker Hub** — free for public repos, integrated with GitHub Actions OIDC,
no separate registry credentials needed beyond `GITHUB_TOKEN`.

**Multi-stage Docker build** — build stage produces the Node bundle; runtime stage copies
only `build/`, `node_modules/` (production only), and `package.json`.
Result: ~160 MB image vs ~700 MB if dev deps were included.

**Non-root container user** — `adduser watchdog` in Dockerfile.
Reduces blast radius if the container is compromised.

## Secrets

Nothing secret is committed. `.env` is in `.gitignore`.
`.env.example` has placeholder strings.
The password hash is generated locally by `scripts/hash-password.mjs` and stored only on
the server in `/srv/watchdog-dashboard/.env`.
