#!/usr/bin/env bash
# Reconcile the public codebox-server with Scaleway.
# Required credentials and configuration arrive through the environment.
# Container creation/update uses the Scaleway Containers v1 HTTPS API with
# mode-0600 temporary config/body files so secret values never appear in
# process command-line arguments.
set -euo pipefail
set +x
umask 077

SCW_CLI=${SCW_CLI:-scw}
CURL_CLI=${CURL_CLI:-curl}
SCW_API_URL=${SCW_API_URL:-https://api.scaleway.com}
DEPLOY_WAIT_ATTEMPTS=${DEPLOY_WAIT_ATTEMPTS:-60}
DEPLOY_WAIT_INTERVAL_SECONDS=${DEPLOY_WAIT_INTERVAL_SECONDS:-5}
HEALTHCHECK_ATTEMPTS=${HEALTHCHECK_ATTEMPTS:-12}
HEALTHCHECK_INTERVAL_SECONDS=${HEALTHCHECK_INTERVAL_SECONDS:-5}
REGION=${SCW_DEFAULT_REGION:-fr-par}
NAMESPACE_NAME=codebox-server
CONTAINER_NAME=codebox-server
SEED_SECRET_NAME=gateway-token-seed
SEED_SECRET_PATH=/gateway
GATEWAY_ALLOWED_SIRETS=${GATEWAY_ALLOWED_SIRETS:-}
TRUSTED_PROXY_HOPS=${TRUSTED_PROXY_HOPS:-1}
PUBLIC_URL=${CODEBOX_SERVER_URL:-https://bootstrap.invalid}

fail() {
  printf '::error::%s\n' "$*" >&2
  exit 1
}

require_env() {
  local name
  for name in "$@"; do
    if [[ -z "${!name:-}" ]]; then
      fail "Missing required environment variable: $name"
    fi
  done
}

require_env \
  SCW_ACCESS_KEY \
  SCW_SECRET_KEY \
  SCW_DEFAULT_ORGANIZATION_ID \
  SCW_DEFAULT_PROJECT_ID \
  SCW_REGISTRY_NAMESPACE \
  PROCONNECT_ISSUER \
  PROCONNECT_CLIENT_ID \
  PROCONNECT_CLIENT_SECRET \
  IMAGE_TAG \
  IMAGE_DIGEST

for tool in "$SCW_CLI" "$CURL_CLI" jq openssl; do
  command -v "$tool" >/dev/null 2>&1 || fail "Required tool is not installed: $tool"
done

case "$REGION" in
  fr-par | nl-ams | pl-waw) ;;
  *) fail "Unsupported gateway region: $REGION" ;;
esac
[[ "$SCW_DEFAULT_ORGANIZATION_ID" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]] || \
  fail 'SCW_DEFAULT_ORGANIZATION_ID must be the organization UUID'
[[ "$SCW_DEFAULT_PROJECT_ID" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]] || \
  fail 'SCW_DEFAULT_PROJECT_ID must be the project UUID, not its name'
[[ "$SCW_REGISTRY_NAMESPACE" =~ ^[a-z0-9][a-z0-9-]*$ ]] || \
  fail 'SCW_REGISTRY_NAMESPACE must be the registry namespace name'
[[ "$PROCONNECT_ISSUER" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?/api/v2$ ]] || \
  fail 'PROCONNECT_ISSUER must be an HTTPS ProConnect issuer URL ending in /api/v2'
[[ "$IMAGE_TAG" =~ ^(codebox-server)-v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?$ ]] || \
  fail 'IMAGE_TAG must be an immutable codebox-server release tag'
[[ "$IMAGE_DIGEST" =~ ^sha256:[0-9a-f]{64}$ ]] || \
  fail 'IMAGE_DIGEST must be a lowercase sha256 digest (sha256:<64 hex>)'
[[ "$PUBLIC_URL" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?$ ]] || \
  fail 'CODEBOX_SERVER_URL must be an HTTPS origin without a path or trailing slash'
[[ "$SCW_API_URL" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?$ ]] || \
  fail 'SCW_API_URL must be an HTTPS origin without a path or trailing slash'
[[ "$TRUSTED_PROXY_HOPS" =~ ^[0-9]+$ ]] || \
  fail 'TRUSTED_PROXY_HOPS must be a non-negative integer'
[[ "$DEPLOY_WAIT_ATTEMPTS" =~ ^[1-9][0-9]*$ ]] || \
  fail 'DEPLOY_WAIT_ATTEMPTS must be a positive integer'
[[ "$DEPLOY_WAIT_INTERVAL_SECONDS" =~ ^[0-9]+$ ]] || \
  fail 'DEPLOY_WAIT_INTERVAL_SECONDS must be a non-negative integer'
[[ "$HEALTHCHECK_ATTEMPTS" =~ ^[1-9][0-9]*$ ]] || \
  fail 'HEALTHCHECK_ATTEMPTS must be a positive integer'
[[ "$HEALTHCHECK_INTERVAL_SECONDS" =~ ^[0-9]+$ ]] || \
  fail 'HEALTHCHECK_INTERVAL_SECONDS must be a non-negative integer'
[[ "$SCW_SECRET_KEY" != *[$'\r\n"\\']* ]] || \
  fail 'SCW_SECRET_KEY contains disallowed control or quote characters'

IMAGE_REFERENCE="rg.$REGION.scw.cloud/$SCW_REGISTRY_NAMESPACE/codebox-server@$IMAGE_DIGEST"
WORK_DIR=$(mktemp -d)
trap 'rm -rf "$WORK_DIR"' EXIT

NAMESPACES_JSON=$("$SCW_CLI" container namespace list \
  "project-id=$SCW_DEFAULT_PROJECT_ID" "name=$NAMESPACE_NAME" "region=$REGION" -o json)
NAMESPACE_COUNT=$(jq 'length' <<<"$NAMESPACES_JSON") || fail 'Could not parse the container namespace list'
[[ "$NAMESPACE_COUNT" -le 1 ]] || fail 'Multiple container namespaces match the deployment name'
if [[ "$NAMESPACE_COUNT" -eq 0 ]]; then
  NAMESPACE_JSON=$("$SCW_CLI" container namespace create \
    "project-id=$SCW_DEFAULT_PROJECT_ID" \
    "name=$NAMESPACE_NAME" \
    'description=Stateless development-secrets server for codebox' \
    "region=$REGION" --wait -o json)
  NAMESPACE_ID=$(jq -r '.id // empty' <<<"$NAMESPACE_JSON")
else
  NAMESPACE_ID=$(jq -r '.[0].id // empty' <<<"$NAMESPACES_JSON")
fi
[[ -n "$NAMESPACE_ID" ]] || fail 'Scaleway returned no container namespace ID'

SECRETS_JSON=$("$SCW_CLI" secret secret list \
  "project-id=$SCW_DEFAULT_PROJECT_ID" \
  "name=$SEED_SECRET_NAME" "path=$SEED_SECRET_PATH" "region=$REGION" -o json)
SECRETS_JSON=$(jq '[.[] | select(.name == $name and .path == $path)]' \
  --arg name "$SEED_SECRET_NAME" --arg path "$SEED_SECRET_PATH" <<<"$SECRETS_JSON") || \
  fail 'Could not parse the token-seed secret list'
SECRET_COUNT=$(jq 'length' <<<"$SECRETS_JSON")
[[ "$SECRET_COUNT" -le 1 ]] || fail 'Multiple Secret Manager entries match the token-seed name and path'
if [[ "$SECRET_COUNT" -eq 0 ]]; then
  SECRET_JSON=$("$SCW_CLI" secret secret create \
    "project-id=$SCW_DEFAULT_PROJECT_ID" \
    "name=$SEED_SECRET_NAME" "path=$SEED_SECRET_PATH" \
    'description=codebox gateway session-token signing seed' \
    'type=opaque' 'protected=true' "region=$REGION" -o json)
  SEED_SECRET_ID=$(jq -r '.id // empty' <<<"$SECRET_JSON")
else
  SEED_SECRET_ID=$(jq -r '.[0].id // empty' <<<"$SECRETS_JSON")
fi
[[ -n "$SEED_SECRET_ID" ]] || fail 'Scaleway returned no token-seed secret ID'

ENABLED_VERSIONS_JSON=$("$SCW_CLI" secret version list "$SEED_SECRET_ID" \
  'status.0=enabled' "region=$REGION" -o json)
ENABLED_VERSION_COUNT=$(jq 'length' <<<"$ENABLED_VERSIONS_JSON") || \
  fail 'Could not parse the token-seed version list'
if [[ "$ENABLED_VERSION_COUNT" -eq 0 ]]; then
  SEED_FILE="$WORK_DIR/token-seed"
  openssl rand 32 | base64 | tr '+/' '-_' | tr -d '=\n' >"$SEED_FILE"
  [[ "$(wc -c <"$SEED_FILE" | tr -d ' ')" == 43 ]] || fail 'Could not generate a valid gateway token seed'
  "$SCW_CLI" secret version create "$SEED_SECRET_ID" \
    "data=@$SEED_FILE" \
    'description=Initial codebox gateway signing seed' \
    'disable-previous=false' "region=$REGION" -o json >/dev/null
  rm -f "$SEED_FILE"
fi

GATEWAY_TOKEN_SEED=$("$SCW_CLI" secret version access "$SEED_SECRET_ID" \
  'revision=latest_enabled' 'raw=true' "region=$REGION")
[[ "$GATEWAY_TOKEN_SEED" =~ ^[A-Za-z0-9_-]{43}$ ]] || \
  fail 'The stored gateway token seed has an unexpected format'
printf '::add-mask::%s\n' "$GATEWAY_TOKEN_SEED"
export GATEWAY_TOKEN_SEED

CONTAINERS_JSON=$("$SCW_CLI" container container list \
  "project-id=$SCW_DEFAULT_PROJECT_ID" "namespace-id=$NAMESPACE_ID" \
  "name=$CONTAINER_NAME" "region=$REGION" -o json)
CONTAINER_COUNT=$(jq 'length' <<<"$CONTAINERS_JSON") || fail 'Could not parse the container list'
[[ "$CONTAINER_COUNT" -le 1 ]] || fail 'Multiple containers match the deployment name'

PAYLOAD_FILE="$WORK_DIR/container-payload.json"
CURL_CFG_FILE="$WORK_DIR/scw-curl.cfg"
printf 'header = "X-Auth-Token: %s"\n' "$SCW_SECRET_KEY" >"$CURL_CFG_FILE"

if [[ "$CONTAINER_COUNT" -eq 0 ]]; then
  # Build the JSON body reading secrets strictly from env.* so no secret value
  # is ever placed on jq or curl command-line arguments.
  jq -n \
    --arg namespace_id "$NAMESPACE_ID" \
    --arg name "$CONTAINER_NAME" \
    --arg image "$IMAGE_REFERENCE" \
    --arg public_url "$PUBLIC_URL" \
    --arg proconnect_issuer "$PROCONNECT_ISSUER" \
    --arg scw_project_id "$SCW_DEFAULT_PROJECT_ID" \
    --arg scw_region "$REGION" \
    --arg allowed_sirets "$GATEWAY_ALLOWED_SIRETS" \
    --arg trusted_proxy_hops "$TRUSTED_PROXY_HOPS" \
    '{
      namespace_id: $namespace_id,
      name: $name,
      description: "Stateless development-secrets server for codebox",
      image: $image,
      port: 8080,
      mvcpu_limit: 512,
      memory_limit_bytes: 1000000000,
      min_scale: 1,
      max_scale: 1,
      privacy: "public",
      protocol: "http1",
      https_connections_only: true,
      environment_variables: {
        GATEWAY_PUBLIC_URL: $public_url,
        PROCONNECT_ISSUER: $proconnect_issuer,
        SCW_PROJECT_ID: $scw_project_id,
        SCW_REGION: $scw_region,
        GATEWAY_ALLOWED_SIRETS: $allowed_sirets,
        TRUSTED_PROXY_HOPS: $trusted_proxy_hops
      },
      secret_environment_variables: {
        GATEWAY_TOKEN_SEED: env.GATEWAY_TOKEN_SEED,
        PROCONNECT_CLIENT_ID: env.PROCONNECT_CLIENT_ID,
        PROCONNECT_CLIENT_SECRET: env.PROCONNECT_CLIENT_SECRET,
        SCW_SECRET_KEY: env.SCW_SECRET_KEY
      }
    }' >"$PAYLOAD_FILE"

  CONTAINER_JSON=$("$CURL_CLI" --fail --silent --show-error \
    --connect-timeout 10 --max-time 60 \
    --config "$CURL_CFG_FILE" \
    -H 'Content-Type: application/json' \
    -X POST \
    --data-binary "@$PAYLOAD_FILE" \
    "$SCW_API_URL/containers/v1/regions/$REGION/containers")
  CONTAINER_ID=$(jq -r '.id // empty' <<<"$CONTAINER_JSON")
else
  CONTAINER_ID=$(jq -r '.[0].id // empty' <<<"$CONTAINERS_JSON")
  [[ -n "$CONTAINER_ID" ]] || fail 'Scaleway returned no existing container ID'

  jq -n \
    --arg image "$IMAGE_REFERENCE" \
    --arg public_url "$PUBLIC_URL" \
    --arg proconnect_issuer "$PROCONNECT_ISSUER" \
    --arg scw_project_id "$SCW_DEFAULT_PROJECT_ID" \
    --arg scw_region "$REGION" \
    --arg allowed_sirets "$GATEWAY_ALLOWED_SIRETS" \
    --arg trusted_proxy_hops "$TRUSTED_PROXY_HOPS" \
    '{
      description: "Stateless development-secrets server for codebox",
      image: $image,
      port: 8080,
      mvcpu_limit: 512,
      memory_limit_bytes: 1000000000,
      min_scale: 1,
      max_scale: 1,
      privacy: "public",
      protocol: "http1",
      https_connection_only: true,
      environment_variables: {
        GATEWAY_PUBLIC_URL: $public_url,
        PROCONNECT_ISSUER: $proconnect_issuer,
        SCW_PROJECT_ID: $scw_project_id,
        SCW_REGION: $scw_region,
        GATEWAY_ALLOWED_SIRETS: $allowed_sirets,
        TRUSTED_PROXY_HOPS: $trusted_proxy_hops
      },
      secret_environment_variables: {
        GATEWAY_TOKEN_SEED: env.GATEWAY_TOKEN_SEED,
        PROCONNECT_CLIENT_ID: env.PROCONNECT_CLIENT_ID,
        PROCONNECT_CLIENT_SECRET: env.PROCONNECT_CLIENT_SECRET,
        SCW_SECRET_KEY: env.SCW_SECRET_KEY
      }
    }' >"$PAYLOAD_FILE"

  CONTAINER_JSON=$("$CURL_CLI" --fail --silent --show-error \
    --connect-timeout 10 --max-time 60 \
    --config "$CURL_CFG_FILE" \
    -H 'Content-Type: application/json' \
    -X PATCH \
    --data-binary "@$PAYLOAD_FILE" \
    "$SCW_API_URL/containers/v1/regions/$REGION/containers/$CONTAINER_ID")
fi
rm -f "$PAYLOAD_FILE" "$CURL_CFG_FILE"
[[ -n "$CONTAINER_ID" ]] || fail 'Scaleway returned no deployed container ID'

CONTAINER_STATUS=
CONTAINER_DOMAIN=
for ((attempt = 1; attempt <= DEPLOY_WAIT_ATTEMPTS; attempt++)); do
  CONTAINER_JSON=$("$SCW_CLI" container container get "$CONTAINER_ID" "region=$REGION" -o json)
  CONTAINER_STATUS=$(jq -r '.status // empty' <<<"$CONTAINER_JSON")
  CONTAINER_DOMAIN=$(jq -r '.domain_name // .public_endpoint // empty' <<<"$CONTAINER_JSON")
  case "$CONTAINER_STATUS" in
    ready)
      break
      ;;
    error | locked)
      fail "Gateway container deployment failed (status: $CONTAINER_STATUS)"
      ;;
  esac
  if (( attempt < DEPLOY_WAIT_ATTEMPTS )); then
    sleep "$DEPLOY_WAIT_INTERVAL_SECONDS"
  fi
done
[[ "$CONTAINER_STATUS" == ready ]] || fail "Gateway container is not ready (status: $CONTAINER_STATUS)"
[[ -n "$CONTAINER_DOMAIN" ]] || fail 'Scaleway returned no public container domain'
case "$CONTAINER_DOMAIN" in
  https://* | http://*) NATIVE_ORIGIN="$CONTAINER_DOMAIN" ;;
  *) NATIVE_ORIGIN="https://$CONTAINER_DOMAIN" ;;
esac

HEALTH_URL="$NATIVE_ORIGIN/healthz"
HEALTHY=false
for ((attempt = 1; attempt <= HEALTHCHECK_ATTEMPTS; attempt++)); do
  if HEALTH_JSON=$("$CURL_CLI" --fail --silent --show-error \
    --connect-timeout 5 --max-time 10 "$HEALTH_URL"); then
    if jq -e '.status == "ok" and .store == "scaleway"' <<<"$HEALTH_JSON" >/dev/null 2>&1; then
      HEALTHY=true
      break
    fi
  fi
  if (( attempt < HEALTHCHECK_ATTEMPTS )); then
    sleep "$HEALTHCHECK_INTERVAL_SECONDS"
  fi
done
[[ "$HEALTHY" == true ]] || \
  fail "Gateway did not return a healthy Scaleway response after $HEALTHCHECK_ATTEMPTS attempts"
printf 'Gateway health check passed: %s\n' "$HEALTH_URL"

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  {
    printf 'container_id=%s\n' "$CONTAINER_ID"
    printf 'container_domain_name=%s\n' "$CONTAINER_DOMAIN"
    printf 'container_status=%s\n' "$CONTAINER_STATUS"
    printf 'native_origin=%s\n' "$NATIVE_ORIGIN"
    printf 'gateway_public_url=%s\n' "$PUBLIC_URL"
  } >>"$GITHUB_OUTPUT"
fi
printf 'Gateway %s is ready; native endpoint: %s; configured public URL: %s\n' \
  "$CONTAINER_ID" "$NATIVE_ORIGIN" "$PUBLIC_URL"
