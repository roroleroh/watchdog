#!/usr/bin/env bash
# update.sh — pull the latest dashboard image; restart if it changed; roll back if the new
# container does not become healthy. Run by watchdog-dashboard-update.timer every 5 minutes.
set -euo pipefail

DIR="/srv/watchdog-dashboard"
COMPOSE=(docker compose -f "$DIR/docker-compose.yml")
IMAGE="ghcr.io/roroleroh/watchdog-dashboard:latest"
CONTAINER="watchdog-dashboard"
LOCK="/run/watchdog-dashboard-update.lock"

log() { echo "$*"; logger -t watchdog-dashboard-update -- "$*" 2>/dev/null || true; }

exec 9>"$LOCK"
flock -n 9 || { log "another update is running"; exit 0; }

wait_healthy() {
	local status=""
	for _ in $(seq 1 30); do
		status=$(docker inspect --format '{{.State.Health.Status}}' "$CONTAINER" 2>/dev/null || echo missing)
		[ "$status" = "healthy" ] && return 0
		sleep 3
	done
	log "container status after 90s: $status"
	return 1
}

OLD_ID=$(docker image inspect --format '{{.Id}}' "$IMAGE" 2>/dev/null || true)
docker pull -q "$IMAGE" >/dev/null
NEW_ID=$(docker image inspect --format '{{.Id}}' "$IMAGE")

RUNNING_ID=$(docker inspect --format '{{.Image}}' "$CONTAINER" 2>/dev/null || true)
if [ "$NEW_ID" = "$RUNNING_ID" ]; then
	exit 0 # already running the latest image
fi

log "updating ${RUNNING_ID:-none} -> $NEW_ID"
"${COMPOSE[@]}" up -d --remove-orphans

if wait_healthy; then
	log "update healthy"
	docker image prune -f >/dev/null 2>&1 || true
	exit 0
fi

if [ -n "$OLD_ID" ] && [ "$OLD_ID" != "$NEW_ID" ]; then
	log "new image unhealthy; rolling back to $OLD_ID"
	docker tag "$OLD_ID" "$IMAGE"
	"${COMPOSE[@]}" up -d --remove-orphans
	wait_healthy && log "rollback healthy" || log "rollback ALSO unhealthy"
else
	log "new image unhealthy and no previous image to roll back to"
fi
exit 1
