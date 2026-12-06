#!/usr/bin/env bash
# update.sh — pull latest image and restart with rollback on failure
# Run via systemd timer: see watchdog-dashboard-update.timer
set -euo pipefail

COMPOSE_FILE="/srv/watchdog-dashboard/docker-compose.yml"
IMAGE="ghcr.io/roroleroh/watchdog-dashboard:latest"
LOG_TAG="watchdog-dashboard-update"

log() { echo "[$(date -u +%Y-%m-%dT%H:%M:%SZ)] $*" | systemd-cat -t "$LOG_TAG" -p info || echo "$*"; }
err() { echo "[$(date -u +%Y-%m-%dT%H:%M:%SZ)] ERROR: $*" | systemd-cat -t "$LOG_TAG" -p err || echo "ERROR: $*" >&2; }

# Record currently running image digest (for rollback comparison)
OLD_ID=$(docker inspect --format '{{.Id}}' "$IMAGE" 2>/dev/null || true)

log "Pulling $IMAGE ..."
docker pull "$IMAGE"

NEW_ID=$(docker inspect --format '{{.Id}}' "$IMAGE" 2>/dev/null || true)
if [[ "$OLD_ID" == "$NEW_ID" && -n "$OLD_ID" ]]; then
  log "Image unchanged — nothing to do."
  exit 0
fi

log "New image detected ($NEW_ID). Restarting service..."

# Rolling restart — compose down/up preserves volumes
if ! docker compose -f "$COMPOSE_FILE" up -d --remove-orphans; then
  err "compose up failed; attempting rollback to previous image..."
  # Tag old image back as latest so the next 'up' uses it
  if [[ -n "$OLD_ID" ]]; then
    docker tag "$OLD_ID" "$IMAGE"
    docker compose -f "$COMPOSE_FILE" up -d --remove-orphans
    err "Rolled back to $OLD_ID"
  fi
  exit 1
fi

# Verify healthcheck passes after restart
sleep 5
if ! docker compose -f "$COMPOSE_FILE" ps | grep -q "healthy\|running"; then
  err "Service unhealthy after update. Check logs: docker compose -f $COMPOSE_FILE logs"
  exit 1
fi

# Prune dangling images to save disk
docker image prune -f --filter label=org.opencontainers.image.title=watchdog-dashboard 2>/dev/null || true

log "Update complete."
