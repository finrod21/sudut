#!/bin/sh
# Minimal self-host installer for Sudut (Linux / Raspberry Pi / ARM64)
set -e

INSTALL_DIR="${INSTALL_DIR:-/opt/sudut}"
DATA_DIR="${DATA_DIR:-$INSTALL_DIR/data}"
ENV_FILE="${ENV_FILE:-$INSTALL_DIR/.env}"

echo "==> Installing Sudut into $INSTALL_DIR"
mkdir -p "$INSTALL_DIR" "$DATA_DIR"

if [ -f "./sudut" ]; then
    cp ./sudut "$INSTALL_DIR/sudut"
elif [ -f "./portal" ]; then
    cp ./portal "$INSTALL_DIR/sudut"
elif command -v go >/dev/null 2>&1; then
    echo "==> Building sudut binary with Go..."
    CGO_ENABLED=0 go build -ldflags="-s -w" -o "$INSTALL_DIR/sudut" ./app
else
    echo "Error: provide a prebuilt ./sudut binary or install Go first." >&2
    exit 1
fi
chmod 755 "$INSTALL_DIR/sudut"

if [ ! -f "$ENV_FILE" ]; then
    printf "Set your Sudut login password: "
    stty -echo 2>/dev/null || true
    read -r PW
    stty echo 2>/dev/null || true
    echo ""
    if [ -z "$PW" ]; then
        echo "Error: password cannot be empty." >&2
        exit 1
    fi
    HASH="$(PORTAL_PASSWORD="$PW" "$INSTALL_DIR/sudut" -hash-password)"
    printf "Public base URL (blank = local only, e.g. https://chat.example.com): "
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
echo "  set -a; . $ENV_FILE; set +a; $INSTALL_DIR/sudut -addr \"\$PORTAL_ADDR\" -db \"\$PORTAL_DB\""
echo ""
echo "Reverse proxy tip: expose ONLY ^/(r|api/public/chat)/ publicly to http://127.0.0.1:8088"
echo "so your admin UI stays private behind VPN or your own auth layer."
