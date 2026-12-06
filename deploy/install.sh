#!/usr/bin/env bash
# install.sh — idempotent installer for watchdog on Oracle Cloud Ubuntu
# Run with: sudo bash install.sh
set -euo pipefail

GITHUB_REPO="roroleroh/watchdog"
INSTALL_DIR="/opt/watchdog"
DATA_DIR="/var/lib/watchdog"
CONFIG_DIR="/etc/watchdog"
BINARY_NAME="watchdog"

# Install prerequisites (jq needed by update.sh for reliable JSON parsing)
echo "==> Installing prerequisites..."
apt-get install -y --no-install-recommends jq curl

# Detect architecture
ARCH="$(uname -m)"
case "$ARCH" in
    x86_64)   GOARCH="amd64" ;;
    aarch64)  GOARCH="arm64" ;;
    *)        echo "Unsupported architecture: $ARCH"; exit 1 ;;
esac

# Detect latest release
echo "==> Detecting latest release..."
LATEST_VERSION=""
if [ -n "${GITHUB_TOKEN:-}" ]; then
    LATEST_VERSION=$(curl -sf -H "Authorization: Bearer $GITHUB_TOKEN" \
        "https://api.github.com/repos/$GITHUB_REPO/releases/latest" \
        | grep '"tag_name"' | sed 's/.*"tag_name": "\(.*\)".*/\1/')
else
    LATEST_VERSION=$(curl -sf \
        "https://api.github.com/repos/$GITHUB_REPO/releases/latest" \
        | grep '"tag_name"' | sed 's/.*"tag_name": "\(.*\)".*/\1/')
fi

if [ -z "$LATEST_VERSION" ]; then
    echo "ERROR: Could not determine latest version. Set GITHUB_TOKEN if repo is private."
    exit 1
fi
echo "    Version: $LATEST_VERSION"

# Create system user
echo "==> Creating watchdog user..."
if ! id watchdog &>/dev/null; then
    useradd --system --no-create-home --shell /usr/sbin/nologin watchdog
fi

# Create directories
echo "==> Creating directories..."
mkdir -p "$INSTALL_DIR/current" "$INSTALL_DIR/previous" "$DATA_DIR" "$CONFIG_DIR"
chown watchdog:watchdog "$DATA_DIR"

# Download binary
ASSET_NAME="${BINARY_NAME}-linux-${GOARCH}"
DOWNLOAD_URL="https://github.com/$GITHUB_REPO/releases/download/$LATEST_VERSION/$ASSET_NAME"
SUMS_URL="https://github.com/$GITHUB_REPO/releases/download/$LATEST_VERSION/SHA256SUMS"

echo "==> Downloading $ASSET_NAME..."
TMPDIR=$(mktemp -d)
trap "rm -rf $TMPDIR" EXIT

CURL_OPTS="-fL"
if [ -n "${GITHUB_TOKEN:-}" ]; then
    CURL_OPTS="$CURL_OPTS -H 'Authorization: Bearer $GITHUB_TOKEN'"
fi

curl $CURL_OPTS -o "$TMPDIR/$ASSET_NAME" "$DOWNLOAD_URL"
curl $CURL_OPTS -o "$TMPDIR/SHA256SUMS" "$SUMS_URL"

# Verify checksum
echo "==> Verifying checksum..."
(cd "$TMPDIR" && grep "$ASSET_NAME" SHA256SUMS | sha256sum -c -)

# Install binary
echo "==> Installing binary..."
if [ -f "$INSTALL_DIR/current/watchdog" ]; then
    cp "$INSTALL_DIR/current/watchdog" "$INSTALL_DIR/previous/watchdog" 2>/dev/null || true
    echo "$LATEST_VERSION" > "$INSTALL_DIR/previous/VERSION" || true
fi

cp "$TMPDIR/$ASSET_NAME" "$INSTALL_DIR/current/watchdog"
chmod 755 "$INSTALL_DIR/current/watchdog"
echo "$LATEST_VERSION" > "$INSTALL_DIR/current/VERSION"

# Set capabilities for ICMP ping
echo "==> Setting capabilities..."
setcap cap_net_raw+ep "$INSTALL_DIR/current/watchdog"

# Install config (if not exists)
if [ ! -f "$CONFIG_DIR/config.yaml" ]; then
    echo "==> Installing example config..."
    cp "$(dirname "$0")/config.example.yaml" "$CONFIG_DIR/config.yaml"
    echo "    IMPORTANT: Edit $CONFIG_DIR/config.yaml before starting watchdog"
fi

# Install update script
echo "==> Installing update script..."
cp "$(dirname "$0")/update.sh" "$INSTALL_DIR/update.sh"
chmod 755 "$INSTALL_DIR/update.sh"

# Install systemd units
echo "==> Installing systemd units..."
SCRIPT_DIR="$(dirname "$0")"
cp "$SCRIPT_DIR/watchdog.service" /etc/systemd/system/
cp "$SCRIPT_DIR/watchdog-keepalive.service" /etc/systemd/system/
cp "$SCRIPT_DIR/watchdog-update.service" /etc/systemd/system/
cp "$SCRIPT_DIR/watchdog-update.timer" /etc/systemd/system/

systemctl daemon-reload

# Install and configure Caddy
echo "==> Installing Caddy..."
if ! command -v caddy &>/dev/null; then
    apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
        | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
        | tee /etc/apt/sources.list.d/caddy-stable.list
    apt-get update && apt-get install -y caddy
fi
cp "$SCRIPT_DIR/Caddyfile" /etc/caddy/Caddyfile
systemctl enable caddy
systemctl restart caddy

# Install ntfy
echo "==> Installing ntfy..."
if ! command -v ntfy &>/dev/null; then
    curl -sSL https://install.ntfy.sh/install.sh | sudo bash
fi
mkdir -p /etc/ntfy /var/cache/ntfy/attachments
cp "$SCRIPT_DIR/ntfy/server.yml" /etc/ntfy/server.yml
systemctl enable ntfy
systemctl restart ntfy

# Open firewall ports (Oracle Ubuntu ships a REJECT rule)
echo "==> Opening iptables ports..."
if ! iptables -C INPUT -p tcp --dport 80 -j ACCEPT 2>/dev/null; then
    iptables -I INPUT -p tcp --dport 80 -j ACCEPT
fi
if ! iptables -C INPUT -p tcp --dport 443 -j ACCEPT 2>/dev/null; then
    iptables -I INPUT -p tcp --dport 443 -j ACCEPT
fi

# Persist iptables rules
if command -v netfilter-persistent &>/dev/null; then
    netfilter-persistent save
else
    apt-get install -y iptables-persistent netfilter-persistent || true
    netfilter-persistent save || true
fi

# Enable and start services
echo "==> Enabling services..."
systemctl enable watchdog.service watchdog-keepalive.service watchdog-update.timer

echo ""
echo "==> Installation complete!"
echo ""
echo "NEXT STEPS:"
echo "  1. Edit $CONFIG_DIR/config.yaml (set ntfy token, topic, etc.)"
echo "  2. Open ports 80 and 443 in the OCI security list (Console → Networking → VCN → Security List)"
echo "  3. Point your DNS records:"
echo "       watchdog-api.ares-studio.net → this server's public IP"
echo "       ntfy.ares-studio.net         → this server's public IP"
echo "  4. Create your first admin API key:"
echo "       sudo -u watchdog /opt/watchdog/current/watchdog apikey create --scope admin --name me"
echo "  5. Start services:"
echo "       systemctl start watchdog watchdog-keepalive watchdog-update.timer"
echo ""
echo "  For ntfy iOS push: Create a user/token in ntfy and add it to config.yaml"
echo "       ntfy user add <username>"
echo "       ntfy token add <username>"
