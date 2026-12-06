# Watchdog Dashboard — Deployment Guide

Deploys the SvelteKit dashboard as a Docker container on a Hetzner VPS managed by Coolify,
with Traefik for TLS termination. A systemd timer polls GHCR every 5 minutes and rolls the
service forward automatically.

## Prerequisites

- Hetzner VPS (Debian/Ubuntu) with Docker ≥ 24 and Docker Compose v2
- Coolify installed (provides the `coolify` Docker network + Traefik)
- Access to GHCR: authenticate with `docker login ghcr.io`

## 1 — Generate a password hash

On any machine with Node ≥ 18:

```sh
node dashboard/scripts/hash-password.mjs
```

Enter your chosen password when prompted. Copy the `scrypt:…` output — you need it in the next step.

## 2 — Create the env file on the server

```sh
mkdir -p /srv/watchdog-dashboard
cp dashboard/.env.example /srv/watchdog-dashboard/.env
# Edit the file and fill in ALL values
nano /srv/watchdog-dashboard/.env
```

Required env vars:

| Variable                  | Description                                                                           |
| ------------------------- | ------------------------------------------------------------------------------------- |
| `WATCHDOG_API_URL`        | Watchdog API base incl. `/api/v1`, e.g. `https://watchdog-api.ares-studio.net/api/v1` |
| `WATCHDOG_API_KEY`        | API key (Bearer token)                                                                |
| `DASHBOARD_PASSWORD_HASH` | Hash from step 1 (`scrypt:N=32768,r=8,p=1:…`)                                         |
| `SESSION_SECRET`          | 32+ random bytes, hex or base64 — `openssl rand -hex 32`                              |
| `ORIGIN`                  | Public URL: `https://uptime.ares-studio.net`                                          |

## 3 — Copy deploy files to the server

```sh
scp dashboard/deploy/docker-compose.yml  root@<server>:/srv/watchdog-dashboard/
scp dashboard/deploy/update.sh           root@<server>:/srv/watchdog-dashboard/
chmod +x /srv/watchdog-dashboard/update.sh
```

## 4 — First deploy

```sh
docker compose -f /srv/watchdog-dashboard/docker-compose.yml pull
docker compose -f /srv/watchdog-dashboard/docker-compose.yml up -d
```

Verify: `curl -s https://uptime.ares-studio.net/healthz` should return `{"status":"ok"}`.

## 5 — Set up automatic updates (systemd timer)

```sh
cp dashboard/deploy/watchdog-dashboard-update.service /etc/systemd/system/
cp dashboard/deploy/watchdog-dashboard-update.timer   /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now watchdog-dashboard-update.timer
```

Check status:

```sh
systemctl status watchdog-dashboard-update.timer
journalctl -t watchdog-dashboard-update -n 50
```

## Coolify integration

If using Coolify's UI instead of raw compose:

1. Create a new "Docker Compose" service in Coolify.
2. Paste the contents of `deploy/docker-compose.yml`.
3. Add all env vars in Coolify's environment panel (do **not** commit them).
4. Coolify handles Traefik routing; remove or adjust the `traefik.*` labels as needed.

## Rollback

The update script saves the previous image ID and tags it back if the new image fails to start.
To roll back manually:

```sh
docker images ghcr.io/roroleroh/watchdog-dashboard --format '{{.ID}} {{.CreatedAt}}' | head -5
docker tag <OLD_ID> ghcr.io/roroleroh/watchdog-dashboard:latest
docker compose -f /srv/watchdog-dashboard/docker-compose.yml up -d
```

## Mock mode

To test the UI without a real watchdog backend:

```sh
MOCK=1 docker compose -f /srv/watchdog-dashboard/docker-compose.yml up -d
```

## Changing the password

On the server, run `/srv/watchdog-dashboard/set-password.sh`. It prompts for the new password
(hidden), hashes it inside the dashboard image, updates `.env` and restarts the container.
