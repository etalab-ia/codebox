#!/usr/bin/env bash
# Cross-service smoke test for the #385 development-secrets server.
# It uses dummy Scaleway/ProConnect values and never calls either provider:
# /healthz only reports the configured store kind.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'kill "${gateway_pid:-}" 2>/dev/null || true; rm -rf "$tmp"' EXIT

cd "$repo_root"
go -C apps/codebox-server build -o "$tmp/codebox-server" ./cmd/codebox-server

PORT=18080 \
PORT_LISTEN=127.0.0.1:18080 \
GATEWAY_PUBLIC_URL=https://gateway.test.local \
GATEWAY_TOKEN_SEED="$(python3 -c 'import base64,os;print(base64.urlsafe_b64encode(os.urandom(32)).decode().rstrip("="))')" \
PROCONNECT_CLIENT_ID=test-client \
PROCONNECT_CLIENT_SECRET=test-secret \
SCW_SECRET_KEY=dummy-not-used \
SCW_PROJECT_ID=00000000-0000-4000-8000-000000000000 \
SCW_REGION=fr-par \
"$tmp/codebox-server" >"$tmp/gateway.log" 2>&1 &
gateway_pid=$!

for _ in $(seq 1 50); do
  if curl -fsS http://127.0.0.1:18080/healthz >/dev/null; then
    break
  fi
  sleep 0.1
done
if ! curl -fsS http://127.0.0.1:18080/healthz | grep -q '"status":"ok"'; then
  echo "gateway did not become ready" >&2
  cat "$tmp/gateway.log" >&2
  exit 1
fi

echo "codebox-server e2e smoke: health OK"
