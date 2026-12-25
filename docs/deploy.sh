#!/usr/bin/env bash
# Build static linux/amd64 Go binary + Vite assets locally and deploy to Hetzner behind shared Caddy.
# Usage: ./docs/deploy.sh root@5.222.32.14 [domain]
set -euo pipefail

if [ $# -lt 1 ]; then
  echo "Usage: $0 root@<VPS_IP> [domain]"
  exit 1
fi

TARGET="$1"
HOST_IP="${TARGET#*@}"
DEFAULT_DOMAIN="gapp.${HOST_IP//./-}.nip.io"
DOMAIN="${2:-${DEFAULT_DOMAIN}}"
REMOTE_DIR="/opt/gapp-docs"
SITES_DIR="/opt/caddy-sites"

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
OUT_BIN="$(mktemp /tmp/gapp-docs.XXXXXX)"
trap 'rm -f "${OUT_BIN}"' EXIT

echo "==> Building @gapp/client + @gapp/react + docs client..."
(cd "${ROOT_DIR}" && npm run build >/dev/null)
(cd "${ROOT_DIR}/docs/client" && [ -d node_modules ] || npm install --no-audit --no-fund)
(cd "${ROOT_DIR}/docs/client" && npm run build)

echo "==> Cross-compiling static linux/amd64 Go server..."
(cd "${ROOT_DIR}/docs/server" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "${OUT_BIN}" .)
chmod +x "${OUT_BIN}"

echo "==> Syncing binary, assets, compose, and Caddy site config to ${TARGET}:${REMOTE_DIR}..."
ssh "${TARGET}" "mkdir -p ${REMOTE_DIR}/public ${SITES_DIR}"
rsync -az "${OUT_BIN}" "${TARGET}:${REMOTE_DIR}/gapp-docs"
rsync -az --delete "${ROOT_DIR}/docs/server/public/" "${TARGET}:${REMOTE_DIR}/public/"
rsync -az "${ROOT_DIR}/docs/docker-compose.yml" "${TARGET}:${REMOTE_DIR}/docker-compose.yml"

ssh "${TARGET}" bash -s "${REMOTE_DIR}" "${SITES_DIR}" "${DOMAIN}" <<'REMOTE'
set -euo pipefail
REMOTE_DIR="$1"
SITES_DIR="$2"
DOMAIN="$3"

cat > "${SITES_DIR}/gapp-docs.caddy" <<EOF
${DOMAIN} {
	encode zstd gzip
	reverse_proxy gapp-docs:8080 {
		lb_try_duration 10s
		lb_try_interval 250ms
	}
}
EOF

cd "${REMOTE_DIR}"
BASE_URL="https://${DOMAIN}" docker compose up -d --force-recreate gapp-docs
docker exec hetzner-caddy-1 caddy reload --config /etc/caddy/Caddyfile
docker ps --filter name=gapp-docs --format 'table {{.Names}}\t{{.Status}}'
REMOTE

echo "==> Live at https://${DOMAIN}"
