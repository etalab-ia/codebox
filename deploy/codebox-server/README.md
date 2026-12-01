# codebox-server deployment

The container is deployed into a dedicated, otherwise empty Scaleway project.
It holds no production infrastructure and no CI/CD secrets. The gateway's IAM
application is scoped to that project only.

## Automated release deployment

A `codebox-server-vX.Y.Z` release created on `main` builds and pushes its image,
then calls the reusable **Deploy codebox server** workflow with the release tag
and the image digest returned by the build. CLI releases and manual rebuilds of
existing tags do not deploy automatically. Deployment verifies that the registry
tag still resolves to the build digest before changing infrastructure, then
rolls out the container pinned to that immutable `@sha256:` digest.

The deploy job uses the `codebox-server` GitHub Environment and shares the
`codebox-server-deploy` concurrency group with manual runs. After reconciliation,
it requires the container to be ready and `/healthz` to return `status: "ok"`
with `store: "scaleway"`. An automatic deployment failure opens a GitHub issue
with the release tag and run URL; the notification job receives no Scaleway
secrets.

## Deploy from the GitHub UI

The manual **Deploy codebox server** path remains available for bootstrap,
PR-branch validation, recovery, and rollback. It requires an immutable image tag
and its expected `sha256:` digest, verifies that the tag resolves to that digest,
installs a pinned, SHA256-verified Scaleway CLI, and performs the same health
checks as automatic deployment.

Configure these settings (in the `codebox-server` GitHub Environment or at
repository level) before the first run:

| Name | Kind | Meaning |
| --- | --- | --- |
| `SCW_ACCESS_KEY` | secret | Access key of the deploy IAM application scoped to the dedicated project |
| `SCW_SECRET_KEY` | secret | Secret key of that deploy IAM application |
| `SCW_ORGANIZATION_ID` | variable | Scaleway organization UUID containing the dedicated project |
| `SCW_PROJECT_ID` | variable | Dedicated project UUID, not its name |
| `PROCONNECT_ISSUER` | variable | Required explicit HTTPS ProConnect OIDC issuer ending in `/api/v2` (`https://fca.integ01.dev-agentconnect.fr/api/v2` for sandbox or `https://auth.agentconnect.gouv.fr/api/v2` for production); deployment fails closed if unset |
| `PROCONNECT_CLIENT_ID` | secret | ProConnect OIDC client ID matching `PROCONNECT_ISSUER` |
| `PROCONNECT_CLIENT_SECRET` | secret | ProConnect OIDC client secret matching `PROCONNECT_ISSUER` |
| `SCW_REGISTRY_NAMESPACE` | variable | Registry namespace name, such as `codebox` |
| `CODEBOX_SERVER_URL` | variable | Final public HTTPS origin; leave unset for the bootstrap run |
| `CODEBOX_SERVER_ALLOWED_SIRETS` | variable | Optional comma-separated project-creation allowlist |

The deploy application needs `ContainersFullAccess`,
`ContainerRegistryReadOnly`, and `SecretManagerFullAccess` on the dedicated
project. Release CI keeps its separate `SCW_REGISTRY_SECRET_KEY` with
`ContainerRegistryFullAccess`; the deploy key can inspect images but cannot push
them. Only `SCW_ACCESS_KEY`, `SCW_SECRET_KEY`, `PROCONNECT_CLIENT_ID`, and
`PROCONNECT_CLIENT_SECRET` are passed explicitly to the reusable workflow.

The `codebox-server` Environment can hold deployment secrets and variables;
repository-level values remain the fallback. Optional environment branch rules
also apply to manual validation runs, so a `main`-only policy disables PR-branch
deployment unless an explicit branch exception is configured.

Use this two-run bootstrap sequence:

1. Register the ProConnect application with the temporary callbacks
   `https://bootstrap.invalid/auth/callback` and
   `https://bootstrap.invalid/auth/logout/callback`, selecting RS256, ES256 or
   HS256 for ID-token and signed-UserInfo signing. Leave `CODEBOX_SERVER_URL`
   unset.
2. Open **Actions → Deploy codebox server → Run workflow**, enter a published
   immutable tag such as `codebox-server-vX.Y.Z` and its expected `sha256:`
   image digest, and run from `main`.
3. The workflow creates or reuses the `codebox-server` namespace and
   container, stores the signing seed in Secret Manager at
   `/gateway/gateway-token-seed`, waits for readiness, and prints the native
   HTTPS endpoint in the run summary. No credential values are printed.
4. Set `CODEBOX_SERVER_URL` to that native origin and replace the temporary
   ProConnect callbacks with `<native-origin>/auth/callback` and
   `<native-origin>/auth/logout/callback` exactly.
5. Rerun the workflow from the GitHub UI with the same image tag and digest.
   This updates the same container with the final public URL and preserves the
   signing seed. Check `<native-origin>/healthz` before attempting a CLI login.

Reruns converge to the selected image and configuration without creating
additional namespaces, containers, or token-seed versions. The workflow never
updates ProConnect or GitHub repository settings automatically. To roll back,
dispatch the manual workflow with the previous immutable tag and its `sha256:`
digest; automatic rollback is deliberately not attempted. Manually rebuilding an
existing release image also leaves the running container unchanged until the
deploy workflow is called.

## Build and publish

PR 5 adds a release-please component for `apps/codebox-server` with the tag
series `codebox-server-vX.Y.Z`. A release for that component builds and pushes
the distroless image from [Dockerfile](Dockerfile) to the Scaleway Container
Registry namespace named by the repository variable `SCW_REGISTRY_NAMESPACE`,
using the repository secret `SCW_REGISTRY_SECRET_KEY` with the fixed Docker
username `nologin`. No secret value is written to the image. The registry image
is named `codebox-server`.

## Operator-local OpenTofu alternative

OpenTofu reads the existing registry namespace and immutable image tag, creates
the Serverless Containers namespace and container, and injects non-secret
configuration plus secret environment variables. Supply all sensitive values
through `TF_VAR_*` or an operator-local `.tfvars` file that is never committed:

```bash
export TF_VAR_project_id="<codebox-dev-secrets project UUID>"
export TF_VAR_scw_access_key="<deploy IAM access key>"
export TF_VAR_scw_secret_key="<deploy IAM secret key>"
export TF_VAR_gateway_public_url="https://<gateway domain>"
export TF_VAR_gateway_token_seed="$(codebox-server -print-token-seed)"
export TF_VAR_proconnect_issuer="<ProConnect OIDC issuer ending in /api/v2>"
export TF_VAR_proconnect_client_id="<ProConnect OIDC client ID>"
export TF_VAR_proconnect_client_secret="<ProConnect OIDC client secret>"
export TF_VAR_registry_namespace_name="<registry namespace>"
export TF_VAR_image_tag="codebox-server-vX.Y.Z"

tofu -chdir=deploy/codebox-server init
tofu -chdir=deploy/codebox-server plan
tofu -chdir=deploy/codebox-server apply
```

`proconnect_issuer` is required and has no default: set it explicitly to the
verified ProConnect sandbox issuer
`https://fca.integ01.dev-agentconnect.fr/api/v2` for sandbox qualification, or
switch to `https://auth.agentconnect.gouv.fr/api/v2` only after the DataPass
authorisation and the production client pair are available.

`gateway_public_url` must match the exact ProConnect redirect URI registered
for the client (`<url>/auth/callback`). Use the container's native HTTPS domain
after the first apply, or a stable custom domain configured before registering
the ProConnect application.

### OpenTofu operator values

| Name | Secret | Meaning |
| --- | --- | --- |
| `project_id` | no | UUID of the dedicated `codebox-dev-secrets` Scaleway project |
| `scw_access_key` | yes | IAM application access key used by OpenTofu and the gateway |
| `scw_secret_key` | yes | IAM application secret key used by OpenTofu and the gateway |
| `gateway_public_url` | no | Public HTTPS origin; ProConnect redirect is `<url>/auth/callback` |
| `gateway_token_seed` | yes | Base64url Ed25519 session-token seed; rotation logs everyone out |
| `proconnect_issuer` | no | Required explicit ProConnect OIDC issuer ending in `/api/v2` (sandbox or production) |
| `proconnect_client_id` | yes | ProConnect OIDC client ID |
| `proconnect_client_secret` | yes | ProConnect OIDC client secret |
| `registry_namespace_name` | no | Existing Scaleway registry namespace; must match `SCW_REGISTRY_NAMESPACE` |
| `registry_image_name` | no | Defaults to `codebox-server` |
| `image_tag` | no | Immutable release tag to deploy, e.g. `codebox-server-vX.Y.Z` |
| `SCW_REGISTRY_SECRET_KEY` | yes (repository secret) | API secret key used by release CI to push the image (`nologin` Docker username) |
| `allowed_sirets` | no | Optional comma-separated SIRET allowlist for project creation |

The CLI build separately consumes `CODEBOX_SERVER_URL` as a repository
variable through `-ldflags`. Forks and unconfigured release builds leave remote
secrets inert; local `secrets import` keeps working.

OpenTofu state contains the secret environment variables above. Keep the state
backend access-controlled and encrypted; never commit `.tfstate` or `.tfvars`.

The container is pinned to exactly one warm replica (`min_scale = max_scale = 1`).
Pending ProConnect login attempts and single-use terminal tickets live in the
gateway process's in-memory `AttemptStore`; multiple replicas would reject
callbacks that land on a different instance and could replay a terminal ticket,
while scaling to zero could discard a login in progress. Raise `max_scale` only
after moving those records to shared storage.
