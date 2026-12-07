#!/usr/bin/env bash
# update.sh — auto-updater for watchdog
# Run by watchdog-update.timer every 5 minutes
set -euo pipefail

GITHUB_REPO="roroleroh/watchdog"
INSTALL_DIR="/opt/watchdog"
DATA_DIR="/var/lib/watchdog"
LOCKFILE="/tmp/watchdog-update.lock"
LOG_TAG="watchdog-update"
BAD_VERSIONS_FILE="$DATA_DIR/bad_versions"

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

# Bug 12: Use bash arrays for CURL_OPTS to handle auth headers safely
CURL_OPTS=(-sf)
if [ -n "${GITHUB_TOKEN:-}" ]; then
    CURL_OPTS+=(-H "Authorization: Bearer $GITHUB_TOKEN")
fi

# Bug 12: Use GitHub API URL to support private repos
API_BASE="https://api.github.com/repos/$GITHUB_REPO"

# Step 1: Get latest version from GitHub
LATEST=$(curl "${CURL_OPTS[@]}" \
    "$API_BASE/releases/latest" \
    | (command -v jq &>/dev/null && jq -r '.tag_name' || grep '"tag_name"' | sed 's/.*"tag_name": "\(.*\)".*/\1/'))

if [ -z "$LATEST" ]; then
    log "Could not determine latest version"
    exit 1
fi

# Bug 13: Skip known-bad versions
if [ -f "$BAD_VERSIONS_FILE" ] && grep -qx "$LATEST" "$BAD_VERSIONS_FILE"; then
    log "Version $LATEST is in bad_versions list, skipping"
    exit 0
fi

CURRENT=""
if [ -f "$INSTALL_DIR/current/VERSION" ]; then
    CURRENT=$(cat "$INSTALL_DIR/current/VERSION")
fi

if [ "$LATEST" = "$CURRENT" ]; then
    exit 0  # Already up to date
fi

log "Updating from $CURRENT to $LATEST..."

# Step 2: Download and verify using GitHub API (supports private repos)
TMPDIR=$(mktemp -d)
trap "rm -rf $TMPDIR" EXIT

# Bug 12: Resolve asset download URL via API so private-repo tokens work
ASSET_URL=$(curl "${CURL_OPTS[@]}" \
    "$API_BASE/releases/tags/$LATEST" \
    | (command -v jq &>/dev/null \
        && jq -r --arg name "$ASSET_NAME" '.assets[] | select(.name==$name) | .url' \
        || grep -A2 "\"$ASSET_NAME\"" | grep '"url"' | head -1 | sed 's/.*"url": "\(.*\)".*/\1/'))

SUMS_URL=$(curl "${CURL_OPTS[@]}" \
    "$API_BASE/releases/tags/$LATEST" \
    | (command -v jq &>/dev/null \
        && jq -r '.assets[] | select(.name=="SHA256SUMS") | .url' \
        || grep -A2 '"SHA256SUMS"' | grep '"url"' | head -1 | sed 's/.*"url": "\(.*\)".*/\1/'))

if [ -z "$ASSET_URL" ] || [ -z "$SUMS_URL" ]; then
    log "Could not find asset URLs in release $LATEST"
    exit 1
fi

# Download via API with Accept header for binary assets
curl "${CURL_OPTS[@]}" -L -H "Accept: application/octet-stream" \
    -o "$TMPDIR/$ASSET_NAME" "$ASSET_URL" || {
    log "Download failed for $ASSET_NAME"
    exit 1
}
curl "${CURL_OPTS[@]}" -L -H "Accept: application/octet-stream" \
    -o "$TMPDIR/SHA256SUMS" "$SUMS_URL" || {
    log "Failed to download SHA256SUMS"
    exit 1
}

(cd "$TMPDIR" && grep "$ASSET_NAME" SHA256SUMS | sha256sum -c -) || {
    log "Checksum verification failed!"
    mkdir -p "$DATA_DIR"
    echo "$LATEST" >> "$BAD_VERSIONS_FILE"
    sort -u "$BAD_VERSIONS_FILE" -o "$BAD_VERSIONS_FILE"
    "$INSTALL_DIR/current/watchdog" notify \
        --title "watchdog update FAILED" \
        --message "Checksum mismatch for $LATEST; staying on ${CURRENT:-unknown}" \
        --priority 4 || true
    exit 1
}

# Step 3: Atomic binary install (bug 11: copy to temp then mv -f)
mkdir -p "$INSTALL_DIR/previous"
if [ -f "$INSTALL_DIR/current/watchdog" ]; then
    cp "$INSTALL_DIR/current/watchdog" "$INSTALL_DIR/previous/watchdog"
    cp "$INSTALL_DIR/current/VERSION" "$INSTALL_DIR/previous/VERSION" 2>/dev/null || true
fi

# Bug 11: Atomic install — write to temp file on the same filesystem then mv
INSTALL_TMP="$INSTALL_DIR/current/watchdog.tmp.$$"
cp "$TMPDIR/$ASSET_NAME" "$INSTALL_TMP"
chmod 755 "$INSTALL_TMP"
mv -f "$INSTALL_TMP" "$INSTALL_DIR/current/watchdog"
echo "$LATEST" > "$INSTALL_DIR/current/VERSION"
setcap cap_net_raw+ep "$INSTALL_DIR/current/watchdog"

systemctl restart watchdog

# Step 4: Poll /health for 30s, verify version matches LATEST (bug 15)
log "Waiting for watchdog to become healthy (expected version: $LATEST)..."
HEALTHY=false
for i in $(seq 1 30); do
    sleep 1
    HEALTH_JSON=$(curl -sf http://127.0.0.1:8080/health 2>/dev/null) || true
    if echo "$HEALTH_JSON" | grep -q '"ok"'; then
        # Bug 15: Verify the running version matches the downloaded version
        RUNNING_VER=$(echo "$HEALTH_JSON" | \
            (command -v jq &>/dev/null && jq -r '.version // empty' \
             || grep '"version"' | sed 's/.*"version": *"\([^"]*\)".*/\1/'))
        if [ "$RUNNING_VER" = "$LATEST" ]; then
            HEALTHY=true
            break
        fi
    fi
done

if ! $HEALTHY; then
    log "Health check failed or version mismatch after 30s, rolling back to $CURRENT..."
    # Bug 13: Mark this version bad so we do not retry it
    mkdir -p "$DATA_DIR"
    echo "$LATEST" >> "$BAD_VERSIONS_FILE"
    sort -u "$BAD_VERSIONS_FILE" -o "$BAD_VERSIONS_FILE"

    if [ -f "$INSTALL_DIR/previous/watchdog" ]; then
        ROLLBACK_TMP="$INSTALL_DIR/current/watchdog.tmp.$$"
        cp "$INSTALL_DIR/previous/watchdog" "$ROLLBACK_TMP"
        chmod 755 "$ROLLBACK_TMP"
        mv -f "$ROLLBACK_TMP" "$INSTALL_DIR/current/watchdog"
        cp "$INSTALL_DIR/previous/VERSION" "$INSTALL_DIR/current/VERSION" 2>/dev/null || true
        setcap cap_net_raw+ep "$INSTALL_DIR/current/watchdog"
        systemctl restart watchdog
    fi

    # Bug 14: Use `watchdog notify` subcommand instead of raw curl
    "$INSTALL_DIR/current/watchdog" notify \
        --title "watchdog update ROLLED BACK" \
        --message "Failed to update to $LATEST, rolled back to ${CURRENT:-unknown}" \
        --priority 4 || true
    exit 1
fi

# Successful updates are only logged; the phone is notified only on failure/rollback.
log "Update to $LATEST complete."
