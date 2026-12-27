#!/bin/sh
# Minimal self-host installer for Personal Portal (Linux / Raspberry Pi / ARM64)
set -e

INSTALL_DIR="${INSTALL_DIR:-/opt/personal-portal}"
DATA_DIR="${DATA_DIR:-$INSTALL_DIR/data}"
ENV_FILE="${ENV_FILE:-$INSTALL_DIR/.env}"

echo "==> Installing Personal Portal into $INSTALL_DIR"
mkdir -p "$INSTALL_DIR" "$DATA_DIR"

if [ -f "./portal" ]; then
    cp ./portal "$INSTALL_DIR/portal"
elif command -v go >/dev/null 2>&1; then
    echo "==> Building portal binary with Go..."
    CGO_ENABLED=0 go build -ldflags="-s -w" -o "$INSTALL_DIR/portal" .
else
    echo "Error: provide a prebuilt ./portal binary or install Go first." >&2
    exit 1
fi
chmod 755 "$INSTALL_DIR/portal"

if [ ! -f "$ENV_FILE" ]; then
    printf "Set your Portal login password: "
    stty -echo 2>/dev/null || true
    read -r PW
    stty echo 2>/dev/null || true
    echo ""
    if [ -z "$PW" ]; then
        echo "Error: password cannot be empty." >&2
        exit 1
    fi
    HASH="$(PORTAL_PASSWORD="$PW" "$INSTALL_DIR/portal" -hash-password)"
    printf "Public base URL (blank = local only, e.g. https://chat.yourdomain.id): "
    read -r PUB_URL
    cat > "$ENV_FILE" <<EOF
PORTAL_ADDR=127.0.0.1:8088
PORTAL_DB=$DATA_DIR/portal.db
PORTAL_PASS_HASH='$HASH'
PORTAL_PUBLIC_URL=$PUB_URL
EOF
    chmod 600 "$ENV_FILE"
    echo "==> Wrote $ENV_FILE (chmod 600)"
else
    echo "==> Keeping existing $ENV_FILE"
fi

echo ""
echo "Done! Run it with:"
echo "  set -a; . $ENV_FILE; set +a; $INSTALL_DIR/portal -addr \"\$PORTAL_ADDR\" -db \"\$PORTAL_DB\""
echo ""
echo "Optional Cloudflare Zero Trust rule (exposes ONLY share links, keeps admin private):"
echo "  Hostname: chat.yourdomain.id  Path: ^/(r|api/public/chat)/  Service: http://localhost:8088"
