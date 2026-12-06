#!/usr/bin/env bash
# update.sh — auto-updater for watchdog
# Run by watchdog-update.timer every 5 minutes
set -euo pipefail

GITHUB_REPO="roroleroh/watchdog"
INSTALL_DIR="/opt/watchdog"
LOCKFILE="/tmp/watchdog-update.lock"
LOG_TAG="watchdog-update"

log() { logger -t "$LOG_TAG" "$*"; echo "$(date -Iseconds) $*" >&2; }

# Exclusive lock (prevent concurrent runs)
exec 200>"$LOCKFILE"
flock -n 200 || { log "Another update is already running, skipping"; exit 0; }

ARCH="$(uname -m)"
case "$ARCH" in
    x86_64)   GOARCH="amd64" ;;
    aarch64)  GOARCH="arm64" ;;
    *)        log "Unsupported architecture: $ARCH"; exit 1 ;;
esac

ASSET_NAME="watchdog-linux-${GOARCH}"

# Step 1: Get latest version from GitHub
CURL_OPTS="-sf"
if [ -n "${GITHUB_TOKEN:-}" ]; then
    CURL_OPTS="$CURL_OPTS -H 'Authorization: Bearer $GITHUB_TOKEN'"
fi

LATEST=$(curl $CURL_OPTS \
    "https://api.github.com/repos/$GITHUB_REPO/releases/latest" \
    | grep '"tag_name"' | sed 's/.*"tag_name": "\(.*\)".*/\1/')

if [ -z "$LATEST" ]; then
    log "Could not determine latest version"
    exit 1
fi

CURRENT=""
if [ -f "$INSTALL_DIR/current/VERSION" ]; then
    CURRENT=$(cat "$INSTALL_DIR/current/VERSION")
fi

if [ "$LATEST" = "$CURRENT" ]; then
    exit 0  # Already up to date
fi

log "Updating from $CURRENT to $LATEST..."

# Step 2: Download and verify
TMPDIR=$(mktemp -d)
trap "rm -rf $TMPDIR" EXIT

DOWNLOAD_URL="https://github.com/$GITHUB_REPO/releases/download/$LATEST/$ASSET_NAME"
SUMS_URL="https://github.com/$GITHUB_REPO/releases/download/$LATEST/SHA256SUMS"

curl $CURL_OPTS -o "$TMPDIR/$ASSET_NAME" "$DOWNLOAD_URL" || {
    log "Download failed for $DOWNLOAD_URL"
    exit 1
}
curl $CURL_OPTS -o "$TMPDIR/SHA256SUMS" "$SUMS_URL" || {
    log "Failed to download SHA256SUMS"
    exit 1
}

(cd "$TMPDIR" && grep "$ASSET_NAME" SHA256SUMS | sha256sum -c -) || {
    log "Checksum verification failed!"
    exit 1
}

# Step 3: Install
mkdir -p "$INSTALL_DIR/previous"
if [ -f "$INSTALL_DIR/current/watchdog" ]; then
    cp "$INSTALL_DIR/current/watchdog" "$INSTALL_DIR/previous/watchdog"
    cp "$INSTALL_DIR/current/VERSION" "$INSTALL_DIR/previous/VERSION" 2>/dev/null || true
fi

cp "$TMPDIR/$ASSET_NAME" "$INSTALL_DIR/current/watchdog"
chmod 755 "$INSTALL_DIR/current/watchdog"
echo "$LATEST" > "$INSTALL_DIR/current/VERSION"
setcap cap_net_raw+ep "$INSTALL_DIR/current/watchdog"

systemctl restart watchdog

# Step 4: Poll /health for 30s
log "Waiting for watchdog to become healthy..."
HEALTHY=false
for i in $(seq 1 30); do
    sleep 1
    STATUS=$(curl -sf http://127.0.0.1:8080/health | grep '"status"' | head -1) || true
    if echo "$STATUS" | grep -q '"ok"'; then
        HEALTHY=true
        break
    fi
done

if ! $HEALTHY; then
    log "Health check failed after 30s, rolling back to $CURRENT..."
    if [ -f "$INSTALL_DIR/previous/watchdog" ]; then
        cp "$INSTALL_DIR/previous/watchdog" "$INSTALL_DIR/current/watchdog"
        cp "$INSTALL_DIR/previous/VERSION" "$INSTALL_DIR/current/VERSION" 2>/dev/null || true
        setcap cap_net_raw+ep "$INSTALL_DIR/current/watchdog"
        systemctl restart watchdog
    fi

    # Notify ntfy about rollback
    NTFY_URL=$(grep 'url:' /etc/watchdog/config.yaml | head -1 | awk '{print $2}')
    NTFY_TOPIC=$(grep 'topic:' /etc/watchdog/config.yaml | head -1 | awk '{print $2}')
    NTFY_TOKEN=$(grep 'token:' /etc/watchdog/config.yaml | head -1 | awk '{print $2}')
    if [ -n "$NTFY_URL" ] && [ -n "$NTFY_TOPIC" ]; then
        curl -sf -X POST "$NTFY_URL" \
            -H "Authorization: Bearer $NTFY_TOKEN" \
            -H "Content-Type: application/json" \
            -d "{\"topic\":\"$NTFY_TOPIC\",\"title\":\"watchdog update ROLLED BACK\",\"message\":\"Failed to update to $LATEST, rolled back to $CURRENT\",\"priority\":4}" || true
    fi
    exit 1
fi

# Step 5: Notify success
NTFY_URL=$(grep 'url:' /etc/watchdog/config.yaml 2>/dev/null | head -1 | awk '{print $2}' || true)
NTFY_TOPIC=$(grep 'topic:' /etc/watchdog/config.yaml 2>/dev/null | head -1 | awk '{print $2}' || true)
NTFY_TOKEN=$(grep 'token:' /etc/watchdog/config.yaml 2>/dev/null | head -1 | awk '{print $2}' || true)
if [ -n "$NTFY_URL" ] && [ -n "$NTFY_TOPIC" ]; then
    curl -sf -X POST "$NTFY_URL" \
        -H "Authorization: Bearer $NTFY_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"topic\":\"$NTFY_TOPIC\",\"title\":\"watchdog updated\",\"message\":\"Updated to $LATEST\",\"priority\":2}" || true
fi

log "Update to $LATEST complete."
