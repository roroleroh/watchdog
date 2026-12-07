#!/usr/bin/env bash
# set-password.sh — set the dashboard login password on the server.
# Prompts (hidden), hashes with scrypt inside the dashboard image, writes
# DASHBOARD_PASSWORD_HASH into /srv/watchdog-dashboard/.env, restarts the container and
# checks that the running container sees the new hash.
#
#   ssh -t root@<server> /srv/watchdog-dashboard/set-password.sh
set -uo pipefail

DIR="/srv/watchdog-dashboard"
ENV_FILE="$DIR/.env"
IMAGE="ghcr.io/roroleroh/watchdog-dashboard:latest"
CONTAINER="watchdog-dashboard"

fail() { echo "ERROR: $*" >&2; echo "Password NOT changed." >&2; exit 1; }

[ -t 0 ] || fail "no terminal for the password prompt — run it with: ssh -t root@<server> $0"

read -rsp "New dashboard password: " pw1 || fail "could not read the password"
echo
read -rsp "Repeat: " pw2 || fail "could not read the password"
echo
[ -n "$pw1" ] || fail "empty password"
[ "$pw1" = "$pw2" ] || fail "the two passwords do not match"
[ ${#pw1} -ge 8 ] || fail "use at least 8 characters"

echo "Hashing..."
# Password goes in on stdin, never on a command line.
HASH=$(printf '%s' "$pw1" | docker run --rm -i --entrypoint node "$IMAGE" -e '
const { scryptSync, randomBytes } = require("node:crypto");
const pw = require("node:fs").readFileSync(0, "utf8");
const N = 32768, r = 8, p = 1, salt = randomBytes(16);
const key = scryptSync(pw, salt, 64, { N, r, p, maxmem: 128 * N * r + 16 * 1024 * 1024 });
process.stdout.write(`scrypt:N=${N},r=${r},p=${p}:${salt.toString("hex")}:${key.toString("hex")}`);
') || fail "hashing failed (is docker running and the image pulled?)"
unset pw1 pw2
[[ "$HASH" == scrypt:* ]] || fail "hashing produced unexpected output"

touch "$ENV_FILE" && chmod 600 "$ENV_FILE" || fail "cannot write $ENV_FILE"
if grep -q '^DASHBOARD_PASSWORD_HASH=' "$ENV_FILE"; then
	sed -i "s|^DASHBOARD_PASSWORD_HASH=.*|DASHBOARD_PASSWORD_HASH=$HASH|" "$ENV_FILE" || fail "cannot update $ENV_FILE"
else
	echo "DASHBOARD_PASSWORD_HASH=$HASH" >>"$ENV_FILE" || fail "cannot update $ENV_FILE"
fi

echo "Restarting dashboard..."
docker compose -f "$DIR/docker-compose.yml" up -d --force-recreate >/dev/null 2>&1 || fail "container restart failed"

if docker exec "$CONTAINER" printenv DASHBOARD_PASSWORD_HASH 2>/dev/null | grep -qxF "$HASH"; then
	echo "Done: password updated and the dashboard is using it."
else
	fail "the .env was updated but the running container does not see the new hash"
fi
