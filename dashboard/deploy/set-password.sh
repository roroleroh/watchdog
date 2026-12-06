#!/usr/bin/env bash
# set-password.sh — set the dashboard login password on the server.
# Prompts (hidden), hashes with scrypt inside the dashboard image, writes
# DASHBOARD_PASSWORD_HASH into /srv/watchdog-dashboard/.env and restarts the container.
set -euo pipefail

DIR="/srv/watchdog-dashboard"
ENV_FILE="$DIR/.env"
IMAGE="ghcr.io/roroleroh/watchdog-dashboard:latest"

read -rsp "New dashboard password: " pw1; echo
read -rsp "Repeat: " pw2; echo
[ -n "$pw1" ] || { echo "empty password" >&2; exit 1; }
[ "$pw1" = "$pw2" ] || { echo "passwords do not match" >&2; exit 1; }
[ ${#pw1} -ge 12 ] || { echo "use at least 12 characters" >&2; exit 1; }

# Password goes in on stdin, never on a command line.
HASH=$(printf '%s' "$pw1" | docker run --rm -i --entrypoint node "$IMAGE" -e '
const { scryptSync, randomBytes } = require("node:crypto");
const pw = require("node:fs").readFileSync(0, "utf8");
const N = 32768, r = 8, p = 1, salt = randomBytes(16);
const key = scryptSync(pw, salt, 64, { N, r, p, maxmem: 128 * N * r + 16 * 1024 * 1024 });
process.stdout.write(`scrypt:N=${N},r=${r},p=${p}:${salt.toString("hex")}:${key.toString("hex")}`);
')
unset pw1 pw2

touch "$ENV_FILE"
chmod 600 "$ENV_FILE"
if grep -q '^DASHBOARD_PASSWORD_HASH=' "$ENV_FILE"; then
	sed -i "s|^DASHBOARD_PASSWORD_HASH=.*|DASHBOARD_PASSWORD_HASH=$HASH|" "$ENV_FILE"
else
	echo "DASHBOARD_PASSWORD_HASH=$HASH" >>"$ENV_FILE"
fi

docker compose -f "$DIR/docker-compose.yml" up -d --force-recreate >/dev/null
echo "Password updated; dashboard restarted."
