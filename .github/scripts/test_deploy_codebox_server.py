#!/usr/bin/env python3
"""Exercise the codebox-server deployment reconciler against stateful fake CLIs."""

import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
DEPLOY_SCRIPT = ROOT / ".github/scripts/deploy-codebox-server.sh"
VERIFY_IMAGE_SCRIPT = ROOT / ".github/scripts/verify-codebox-server-image.sh"
WORKFLOW = ROOT / ".github/workflows/deploy-codebox-server.yml"
RELEASE_WORKFLOW = ROOT / ".github/workflows/release-please.yml"
RELEASE_CONFIG = ROOT / ".github/release-please/codebox-server.config.json"
PROJECT_ID = "11111111-1111-4111-8111-111111111111"
ORGANIZATION_ID = "22222222-2222-4222-8222-222222222222"
DOMAIN = "codeboxsecretsgateway.functions.fnc.fr-par.scw.cloud"
IMAGE_DIGEST = "sha256:" + "a" * 64
OTHER_IMAGE_DIGEST = "sha256:" + "b" * 64
SANDBOX_ISSUER = "https://fca.integ01.dev-agentconnect.fr/api/v2"

FAKE_SCW = r'''#!/usr/bin/env python3
import json
import os
from pathlib import Path
import sys

log_path = os.environ.get("FAKE_SCW_LOG")
if log_path:
    with Path(log_path).open("a") as stream:
        stream.write(json.dumps(sys.argv[1:]) + "\n")

state_path = Path(os.environ["FAKE_SCW_STATE"])
if state_path.exists():
    state = json.loads(state_path.read_text())
else:
    state = {
        "namespaces": [], "containers": [], "secrets": [], "versions": {},
        "namespace_creations": 0, "container_creations": 0,
        "container_updates": 0, "secret_creations": 0, "version_creations": 0,
        "pending_polls": 0, "terminal_status": None,
    }

args = sys.argv[1:]
json_output = False
wait = False
filtered = []
i = 0
while i < len(args):
    if args[i] == "-o":
        json_output = args[i + 1] == "json"
        i += 2
    elif args[i] == "--wait":
        wait = True
        i += 1
    else:
        filtered.append(args[i])
        i += 1
args = filtered


def fail(message):
    print(message, file=sys.stderr)
    sys.exit(2)


def save():
    state_path.write_text(json.dumps(state))


def emit(value, raw=False):
    save()
    if raw:
        sys.stdout.write(value)
    else:
        print(json.dumps(value))


def values(tokens):
    positional = []
    result = {}
    for token in tokens:
        if "=" not in token:
            positional.append(token)
            continue
        key, value = token.split("=", 1)
        if value == "true":
            value = True
        elif value == "false":
            value = False
        elif value.isdigit():
            value = int(value)
        result[key] = value
    return positional, result


def filtered_resources(items, options):
    result = items
    for argument, field in (("project-id", "project_id"), ("namespace-id", "namespace_id"), ("name", "name"), ("path", "path")):
        if argument in options:
            result = [item for item in result if item.get(field) == options[argument]]
    return result


def apply_options(item, options):
    for key, value in options.items():
        item[key.replace("-", "_")] = value


if len(args) < 3:
    fail("not enough arguments")
command = tuple(args[:3])
if " ".join(command) in state.get("fail_commands", []):
    fail("injected CLI failure")
positional, options = values(args[3:])

if command == ("container", "namespace", "list"):
    emit(filtered_resources(state["namespaces"], options))
elif command == ("container", "namespace", "create"):
    if not wait:
        fail("namespace create did not wait")
    state["namespace_creations"] += 1
    item = {"id": "namespace-1", "status": "ready"}
    apply_options(item, options)
    state["namespaces"].append(item)
    emit(item)
elif command == ("secret", "secret", "list"):
    emit(filtered_resources(state["secrets"], options))
elif command == ("secret", "secret", "create"):
    state["secret_creations"] += 1
    item = {"id": "seed-secret-1"}
    apply_options(item, options)
    state["secrets"].append(item)
    state["versions"][item["id"]] = []
    emit(item)
elif command == ("secret", "version", "list"):
    secret_id = positional[0]
    versions = state["versions"].get(secret_id, [])
    if options.get("status.0") == "enabled":
        versions = [version for version in versions if version["status"] == "enabled"]
    emit([{k: v for k, v in version.items() if k != "data"} for version in versions])
elif command == ("secret", "version", "create"):
    secret_id = positional[0]
    source = options["data"]
    if not source.startswith("@"):
        fail("version data was not passed by file")
    data = Path(source[1:]).read_text()
    versions = state["versions"].setdefault(secret_id, [])
    revision = len(versions) + 1
    versions.append({"revision": revision, "status": "enabled", "data": data})
    state["version_creations"] += 1
    emit({"revision": revision, "status": "enabled"})
elif command == ("secret", "version", "access"):
    secret_id = positional[0]
    versions = [v for v in state["versions"].get(secret_id, []) if v["status"] == "enabled"]
    if not versions:
        fail("no enabled version")
    data = versions[-1]["data"]
    if options.get("raw") is True:
        emit(data, raw=True)
    else:
        emit({"data": data})
elif command == ("container", "container", "list"):
    emit(filtered_resources(state["containers"], options))
elif command == ("container", "container", "get"):
    container_id = positional[0]
    matches = [item for item in state["containers"] if item["id"] == container_id]
    if len(matches) != 1:
        fail("container not found")
    item = matches[0]
    if state.get("pending_polls", 0) > 0:
        state["pending_polls"] -= 1
        item["status"] = "pending"
    elif state.get("terminal_status"):
        item["status"] = state["terminal_status"]
    else:
        item["status"] = "ready"
    emit(item)
else:
    fail("unsupported fake command: " + " ".join(command))
'''

FAKE_CURL = r'''#!/usr/bin/env python3
import json
import os
from pathlib import Path
import sys

args = sys.argv[1:]
log = os.environ.get("FAKE_CURL_LOG")
if log:
    with Path(log).open("a") as stream:
        stream.write(json.dumps(args) + "\n")

url = args[-1]
if "/containers/v1/regions/" in url:
    method = "GET"
    cfg_path = None
    data_path = None
    i = 0
    while i < len(args):
        if args[i] == "-X":
            method = args[i + 1]
            i += 2
        elif args[i] == "--config":
            cfg_path = Path(args[i + 1])
            i += 2
        elif args[i] == "--data-binary":
            val = args[i + 1]
            if not val.startswith("@"):
                print("payload must be passed via @file", file=sys.stderr)
                sys.exit(2)
            data_path = Path(val[1:])
            i += 2
        else:
            i += 1
    if not cfg_path or not cfg_path.exists():
        print("missing --config auth file", file=sys.stderr)
        sys.exit(2)
    cfg_mode = cfg_path.stat().st_mode & 0o777
    if cfg_mode & 0o077:
        print(f"insecure curl config permissions: {oct(cfg_mode)}", file=sys.stderr)
        sys.exit(2)
    cfg_text = cfg_path.read_text()
    if f'header = "X-Auth-Token: {os.environ["SCW_SECRET_KEY"]}"' not in cfg_text:
        print("missing X-Auth-Token header in curl config", file=sys.stderr)
        sys.exit(2)
    if not data_path or not data_path.exists():
        print("missing payload file", file=sys.stderr)
        sys.exit(2)
    payload_mode = data_path.stat().st_mode & 0o777
    if payload_mode & 0o077:
        print(f"insecure payload permissions: {oct(payload_mode)}", file=sys.stderr)
        sys.exit(2)
    payload = json.loads(data_path.read_text())

    state_path = Path(os.environ["FAKE_SCW_STATE"])
    state = json.loads(state_path.read_text())
    if method == "POST":
        if payload.get("https_connections_only") is not True:
            print("create requires https_connections_only=true", file=sys.stderr)
            sys.exit(2)
        ns_id = payload["namespace_id"]
        namespaces = [n for n in state["namespaces"] if n["id"] == ns_id]
        if len(namespaces) != 1:
            print("namespace not found", file=sys.stderr)
            sys.exit(2)
        item = {
            "id": "container-1",
            "status": "pending",
            "domain_name": "codeboxsecretsgateway.functions.fnc.fr-par.scw.cloud",
            "project_id": namespaces[0]["project_id"],
        }
        item.update(payload)
        state["containers"].append(item)
        state["container_creations"] += 1
        state_path.write_text(json.dumps(state))
        print(json.dumps(item))
        sys.exit(0)
    elif method == "PATCH":
        if "name" in payload or "namespace_id" in payload:
            print("update must not include name or namespace_id", file=sys.stderr)
            sys.exit(2)
        if payload.get("https_connection_only") is not True or "https_connections_only" in payload:
            print("update requires singular https_connection_only=true", file=sys.stderr)
            sys.exit(2)
        container_id = url.rstrip("/").split("/")[-1]
        matches = [c for c in state["containers"] if c["id"] == container_id]
        if len(matches) != 1:
            print("container not found", file=sys.stderr)
            sys.exit(2)
        matches[0].update(payload)
        matches[0]["status"] = "pending"
        state["container_updates"] += 1
        state_path.write_text(json.dumps(state))
        print(json.dumps(matches[0]))
        sys.exit(0)
    else:
        print("unexpected API method: " + method, file=sys.stderr)
        sys.exit(2)

if os.environ.get("FAKE_CURL_FAIL") == "1":
    sys.exit(22)
print(os.environ.get("FAKE_HEALTH_JSON", '{"status":"ok","store":"scaleway"}'))
'''

FAKE_DOCKER = r'''#!/usr/bin/env python3
import json
import os
from pathlib import Path
import sys

args = sys.argv[1:]
Path(os.environ["FAKE_DOCKER_LOG"]).write_text(json.dumps(args))
expected = [
    "buildx", "imagetools", "inspect", os.environ["IMAGE_REFERENCE"],
    "--format", "{{json .Manifest}}",
]
if args != expected:
    print("unexpected docker arguments: " + repr(args), file=sys.stderr)
    sys.exit(2)
print(json.dumps({"digest": os.environ["FAKE_IMAGE_DIGEST"]}))
'''


def empty_state():
    return {
        "namespaces": [],
        "containers": [],
        "secrets": [],
        "versions": {},
        "namespace_creations": 0,
        "container_creations": 0,
        "container_updates": 0,
        "secret_creations": 0,
        "version_creations": 0,
        "pending_polls": 0,
        "terminal_status": None,
    }


class ImageDigestTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.fake_docker = self.directory / "docker"
        self.fake_docker.write_text(FAKE_DOCKER)
        self.fake_docker.chmod(0o755)
        self.docker_log = self.directory / "docker-log"
        self.env = os.environ.copy()
        self.env.update({
            "DOCKER_CLI": str(self.fake_docker),
            "EXPECTED_IMAGE_DIGEST": IMAGE_DIGEST,
            "FAKE_IMAGE_DIGEST": IMAGE_DIGEST,
            "FAKE_DOCKER_LOG": str(self.docker_log),
            "IMAGE_REFERENCE": "rg.fr-par.scw.cloud/codebox/codebox-server:codebox-server-v0.3.0",
        })

    def run_verify(self, overrides=None, expected=0):
        env = self.env.copy()
        if overrides:
            env.update(overrides)
        result = subprocess.run(
            ["bash", str(VERIFY_IMAGE_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertEqual(
            expected, result.returncode,
            f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}",
        )
        return result

    def test_matching_digest_passes_and_inspects_the_release_tag(self):
        result = self.run_verify()
        self.assertIn("Verified", result.stdout)
        args = json.loads(self.docker_log.read_text())
        self.assertEqual(self.env["IMAGE_REFERENCE"], args[3])
        self.assertEqual("{{json .Manifest}}", args[-1])

    def test_mismatched_digest_fails(self):
        result = self.run_verify({"FAKE_IMAGE_DIGEST": OTHER_IMAGE_DIGEST}, expected=1)
        self.assertIn("Image digest mismatch", result.stderr)
        self.assertIn(OTHER_IMAGE_DIGEST, result.stderr)

    def test_invalid_expected_digest_fails_before_registry_access(self):
        result = self.run_verify({"EXPECTED_IMAGE_DIGEST": "invalid"}, expected=1)
        self.assertIn("must be a lowercase sha256 digest", result.stderr)
        self.assertFalse(self.docker_log.exists())


class DeploymentTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.state_path = self.directory / "state.json"
        self.output_path = self.directory / "github-output"
        self.fake_path = self.directory / "scw"
        self.fake_path.write_text(FAKE_SCW)
        self.fake_path.chmod(0o755)
        self.scw_log = self.directory / "scw-log"
        self.fake_curl = self.directory / "curl"
        self.fake_curl.write_text(FAKE_CURL)
        self.fake_curl.chmod(0o755)
        self.curl_log = self.directory / "curl-log"
        self.env = os.environ.copy()
        self.env.update({
            "PATH": str(self.directory) + os.pathsep + self.env["PATH"],
            "FAKE_SCW_STATE": str(self.state_path),
            "FAKE_SCW_LOG": str(self.scw_log),
            "GITHUB_OUTPUT": str(self.output_path),
            "SCW_CLI": "scw",
            "CURL_CLI": str(self.fake_curl),
            "FAKE_CURL_LOG": str(self.curl_log),
            "DEPLOY_WAIT_ATTEMPTS": "3",
            "DEPLOY_WAIT_INTERVAL_SECONDS": "0",
            "HEALTHCHECK_ATTEMPTS": "2",
            "HEALTHCHECK_INTERVAL_SECONDS": "0",
            "SCW_ACCESS_KEY": "test-access-key",
            "SCW_SECRET_KEY": "test-scw-secret",
            "SCW_DEFAULT_ORGANIZATION_ID": ORGANIZATION_ID,
            "SCW_DEFAULT_PROJECT_ID": PROJECT_ID,
            "SCW_DEFAULT_REGION": "fr-par",
            "SCW_REGISTRY_NAMESPACE": "codebox",
            "PROCONNECT_ISSUER": SANDBOX_ISSUER,
            "PROCONNECT_CLIENT_ID": "test-proconnect-id",
            "PROCONNECT_CLIENT_SECRET": "test-proconnect-secret",
            "IMAGE_TAG": "codebox-server-v0.2.0",
            "IMAGE_DIGEST": IMAGE_DIGEST,
        })
        self.env.pop("CODEBOX_SERVER_URL", None)

    def state(self):
        return json.loads(self.state_path.read_text())

    def run_deploy(self, overrides=None, expected=0):
        env = self.env.copy()
        if overrides:
            env.update(overrides)
        result = subprocess.run(
            ["bash", str(DEPLOY_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertEqual(
            expected, result.returncode,
            f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}",
        )
        return result

    def assert_no_unmasked_secrets(self, result, seed):
        output = re.sub(r"::add-mask::[^\n]*", "", result.stdout + result.stderr)
        secrets_list = ("test-access-key", "test-scw-secret", "test-proconnect-id", "test-proconnect-secret", seed)
        for value in secrets_list:
            self.assertNotIn(value, output)
        for log_file in (self.scw_log, self.curl_log):
            if log_file.exists():
                argv_text = log_file.read_text()
                for value in secrets_list:
                    self.assertNotIn(value, argv_text, f"secret leaked into process argv log {log_file.name}")

    def test_bootstrap_rerun_and_final_url_converge(self):
        first = self.run_deploy()
        initial = self.state()
        namespace_id = initial["namespaces"][0]["id"]
        container_id = initial["containers"][0]["id"]
        seed = initial["versions"]["seed-secret-1"][0]["data"]
        self.assertEqual(1, initial["namespace_creations"])
        self.assertEqual(1, initial["container_creations"])
        self.assertEqual(1, initial["secret_creations"])
        self.assertEqual(1, initial["version_creations"])
        self.assertEqual("https://bootstrap.invalid", initial["containers"][0]["environment_variables"]["GATEWAY_PUBLIC_URL"])
        self.assertEqual(SANDBOX_ISSUER, initial["containers"][0]["environment_variables"]["PROCONNECT_ISSUER"])
        self.assertEqual("1", initial["containers"][0]["environment_variables"]["TRUSTED_PROXY_HOPS"])
        self.assertEqual(seed, initial["containers"][0]["secret_environment_variables"]["GATEWAY_TOKEN_SEED"])
        self.assertTrue(initial["containers"][0]["https_connections_only"])
        self.assertEqual(512, initial["containers"][0]["mvcpu_limit"])
        self.assertEqual(1000000000, initial["containers"][0]["memory_limit_bytes"])
        self.assertEqual(
            f"rg.fr-par.scw.cloud/codebox/codebox-server@{IMAGE_DIGEST}",
            initial["containers"][0]["image"],
        )
        self.assertIn("native endpoint: https://" + DOMAIN, first.stdout)
        health_args = json.loads(self.curl_log.read_text().splitlines()[-1])
        self.assertEqual("https://" + DOMAIN + "/healthz", health_args[-1])
        self.assert_no_unmasked_secrets(first, seed)

        second = self.run_deploy()
        repeated = self.state()
        self.assertEqual(namespace_id, repeated["namespaces"][0]["id"])
        self.assertEqual(container_id, repeated["containers"][0]["id"])
        self.assertEqual(seed, repeated["versions"]["seed-secret-1"][0]["data"])
        self.assertEqual(1, repeated["namespace_creations"])
        self.assertEqual(1, repeated["container_creations"])
        self.assertEqual(1, repeated["secret_creations"])
        self.assertEqual(1, repeated["version_creations"])
        self.assertEqual(1, repeated["container_updates"])
        self.assert_no_unmasked_secrets(second, seed)

        final_url = "https://" + DOMAIN
        third = self.run_deploy({
            "CODEBOX_SERVER_URL": final_url,
            "IMAGE_TAG": "codebox-server-v0.2.1",
            "IMAGE_DIGEST": OTHER_IMAGE_DIGEST,
        })
        final = self.state()
        self.assertEqual(1, len(final["namespaces"]))
        self.assertEqual(1, len(final["containers"]))
        self.assertEqual(container_id, final["containers"][0]["id"])
        self.assertEqual(seed, final["versions"]["seed-secret-1"][0]["data"])
        self.assertEqual(final_url, final["containers"][0]["environment_variables"]["GATEWAY_PUBLIC_URL"])
        self.assertEqual(
            f"rg.fr-par.scw.cloud/codebox/codebox-server@{OTHER_IMAGE_DIGEST}",
            final["containers"][0]["image"],
        )
        self.assertEqual(2, final["container_updates"])
        self.assert_no_unmasked_secrets(third, seed)

    def test_waits_for_pending_container_and_fails_fast_on_error(self):
        state = empty_state()
        state["pending_polls"] = 2
        self.state_path.write_text(json.dumps(state))
        self.run_deploy()
        self.assertEqual("ready", self.state()["containers"][0]["status"])

        state = self.state()
        state["terminal_status"] = "error"
        self.state_path.write_text(json.dumps(state))
        failed = self.run_deploy(expected=1)
        self.assertIn("deployment failed (status: error)", failed.stderr)

    def test_recovers_secret_metadata_without_a_version(self):
        state = empty_state()
        state["secrets"] = [{
            "id": "seed-secret-1", "project_id": PROJECT_ID,
            "name": "gateway-token-seed", "path": "/gateway",
        }]
        state["versions"] = {"seed-secret-1": []}
        self.state_path.write_text(json.dumps(state))
        result = self.run_deploy()
        recovered = self.state()
        self.assertEqual(1, recovered["version_creations"])
        self.assertEqual(1, len(recovered["versions"]["seed-secret-1"]))
        self.assert_no_unmasked_secrets(result, recovered["versions"]["seed-secret-1"][0]["data"])

    def test_current_release_tag_deploys_by_immutable_digest(self):
        self.run_deploy({"IMAGE_TAG": "codebox-server-v0.2.0", "IMAGE_DIGEST": IMAGE_DIGEST})
        state = self.state()
        self.assertEqual(
            f"rg.fr-par.scw.cloud/codebox/codebox-server@{IMAGE_DIGEST}",
            state["containers"][0]["image"],
        )

    def test_missing_proconnect_issuer_fails_before_any_cli_call(self):
        env = self.env.copy()
        env.pop("PROCONNECT_ISSUER")
        result = subprocess.run(
            ["bash", str(DEPLOY_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertNotEqual(0, result.returncode)
        self.assertIn("Missing required environment variable: PROCONNECT_ISSUER", result.stderr)
        self.assertFalse(self.state_path.exists())

    def test_missing_or_invalid_image_digest_fails_before_any_cli_call(self):
        env = self.env.copy()
        env.pop("IMAGE_DIGEST")
        result = subprocess.run(
            ["bash", str(DEPLOY_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertNotEqual(0, result.returncode)
        self.assertIn("Missing required environment variable: IMAGE_DIGEST", result.stderr)
        self.assertFalse(self.state_path.exists())

        bad = self.run_deploy({"IMAGE_DIGEST": "not-a-digest"}, expected=1)
        self.assertIn("must be a lowercase sha256 digest", bad.stderr)
        self.assertFalse(self.state_path.exists())

    def test_missing_organization_id_fails_before_any_cli_call(self):
        env = self.env.copy()
        env.pop("SCW_DEFAULT_ORGANIZATION_ID")
        result = subprocess.run(
            ["bash", str(DEPLOY_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertNotEqual(0, result.returncode)
        self.assertIn("Missing required environment variable: SCW_DEFAULT_ORGANIZATION_ID", result.stderr)
        self.assertFalse(self.state_path.exists())

    def test_missing_credentials_fail_before_any_cli_call(self):
        env = self.env.copy()
        env.pop("PROCONNECT_CLIENT_SECRET")
        result = subprocess.run(
            ["bash", str(DEPLOY_SCRIPT)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertNotEqual(0, result.returncode)
        self.assertIn("Missing required environment variable: PROCONNECT_CLIENT_SECRET", result.stderr)
        self.assertFalse(self.state_path.exists())

    def test_invalid_public_url_fails_before_any_cli_call(self):
        result = self.run_deploy(
            {"CODEBOX_SERVER_URL": "https://gateway.example/path"}, expected=1,
        )
        self.assertIn("must be an HTTPS origin", result.stderr)
        self.assertFalse(self.state_path.exists())

    def test_duplicate_namespace_fails_closed(self):
        state = empty_state()
        for suffix in ("a", "b"):
            state["namespaces"].append({
                "id": "namespace-" + suffix, "project_id": PROJECT_ID,
                "name": "codebox-server", "status": "ready",
            })
        self.state_path.write_text(json.dumps(state))
        result = self.run_deploy(expected=1)
        self.assertIn("Multiple container namespaces", result.stderr)
        self.assertEqual([], self.state()["containers"])

    def test_duplicate_container_fails_closed(self):
        self.run_deploy()
        state = self.state()
        duplicate = dict(state["containers"][0])
        duplicate["id"] = "container-2"
        state["containers"].append(duplicate)
        self.state_path.write_text(json.dumps(state))
        result = self.run_deploy(expected=1)
        self.assertIn("Multiple containers", result.stderr)
        self.assertEqual(0, self.state()["container_updates"])

    def test_cli_failure_can_be_retried_without_duplicates(self):
        state = empty_state()
        state["fail_commands"] = ["secret secret list"]
        self.state_path.write_text(json.dumps(state))
        result = self.run_deploy(expected=2)
        self.assertIn("injected CLI failure", result.stderr)
        self.assertNotIn("is ready; native endpoint", result.stdout)
        self.assertEqual([], self.state()["containers"])
        state = self.state()
        state["fail_commands"] = []
        self.state_path.write_text(json.dumps(state))
        self.run_deploy()
        recovered = self.state()
        self.assertEqual(1, recovered["namespace_creations"])
        self.assertEqual(1, recovered["container_creations"])
        self.assertEqual(1, len(recovered["containers"]))

    def test_unhealthy_gateway_response_fails_after_retries(self):
        result = self.run_deploy(
            {"FAKE_HEALTH_JSON": '{"status":"ok","store":"memory"}'},
            expected=1,
        )
        self.assertIn("did not return a healthy Scaleway response", result.stderr)
        # 1 API POST create + 2 healthcheck GET attempts
        self.assertEqual(3, len(self.curl_log.read_text().splitlines()))
        self.assertEqual(1, self.state()["container_creations"])

    def test_release_component_and_image_are_renamed(self):
        config = json.loads(RELEASE_CONFIG.read_text())
        self.assertEqual("codebox-server", config["packages"]["apps/codebox-server"]["component"])
        workflow = RELEASE_WORKFLOW.read_text()
        self.assertIn("build-codebox-server-container:", workflow)
        self.assertIn("codebox-server-*)", workflow)
        self.assertNotIn("codebox-server-* | codebox-server-*)", workflow)
        self.assertIn("/codebox-server:${{ needs.release-please.outputs.codebox_server_tag_name }}", workflow)

    def test_release_deploys_only_new_server_images(self):
        workflow = RELEASE_WORKFLOW.read_text()
        self.assertIn("image_digest: ${{ steps.image.outputs.digest }}", workflow)
        self.assertRegex(
            workflow,
            r"- id: image\n\s+uses: docker/build-push-action@[0-9a-f]{40}\b",
        )
        deploy = workflow.split("  deploy-codebox-server:\n", 1)[1].split(
            "\n  notify-codebox-server-deployment-failure:", 1
        )[0]
        for snippet in (
            "needs: [release-please, build-codebox-server-container]",
            "github.event_name == 'push' &&",
            "needs.release-please.outputs.codebox_server_release_created == 'true' &&",
            "needs.build-codebox-server-container.result == 'success'",
            "uses: ./.github/workflows/deploy-codebox-server.yml",
            "image_tag: ${{ needs.release-please.outputs.codebox_server_tag_name }}",
            "image_digest: ${{ needs.build-codebox-server-container.outputs.image_digest }}",
            "SCW_ACCESS_KEY: ${{ secrets.SCW_ACCESS_KEY }}",
            "SCW_SECRET_KEY: ${{ secrets.SCW_SECRET_KEY }}",
            "PROCONNECT_CLIENT_ID: ${{ secrets.PROCONNECT_CLIENT_ID }}",
            "PROCONNECT_CLIENT_SECRET: ${{ secrets.PROCONNECT_CLIENT_SECRET }}",
        ):
            self.assertIn(snippet, deploy)
        self.assertNotIn("secrets: inherit", deploy)

        notification = workflow.split("  notify-codebox-server-deployment-failure:", 1)[1]
        self.assertIn("always() &&", notification)
        self.assertIn("github.event_name == 'push' &&", notification)
        self.assertIn("needs.deploy-codebox-server.result == 'failure'", notification)
        self.assertIn("issues: write", notification)
        self.assertIn("gh issue create", notification)
        self.assertNotIn("SCW_", notification)

    def test_workflow_is_reusable_and_serialized(self):
        workflow = WORKFLOW.read_text()
        self.assertIn("name: Deploy codebox server", workflow)
        self.assertIn("workflow_dispatch:", workflow)
        self.assertIn("workflow_call:", workflow)
        self.assertIn("environment: codebox-server", workflow)
        self.assertIn("    concurrency:\n      group: codebox-server-deploy", workflow)
        self.assertIn("cancel-in-progress: false", workflow)
        self.assertNotIn("if: github.ref", workflow)
        self.assertIn("SCW_DEFAULT_ORGANIZATION_ID: ${{ vars.SCW_ORGANIZATION_ID }}", workflow)
        self.assertIn("SCW_ACCESS_KEY: ${{ secrets.SCW_ACCESS_KEY }}", workflow)
        self.assertIn("SCW_SECRET_KEY: ${{ secrets.SCW_SECRET_KEY }}", workflow)
        self.assertIn("SCW_DEFAULT_PROJECT_ID: ${{ vars.SCW_PROJECT_ID }}", workflow)
        self.assertIn("PROCONNECT_ISSUER: ${{ vars.PROCONNECT_ISSUER }}", workflow)
        self.assertIn("PROCONNECT_CLIENT_ID: ${{ secrets.PROCONNECT_CLIENT_ID }}", workflow)
        self.assertIn("PROCONNECT_CLIENT_SECRET: ${{ secrets.PROCONNECT_CLIENT_SECRET }}", workflow)
        self.assertIn("TRUSTED_PROXY_HOPS: \"1\"", workflow)
        self.assertIn("IMAGE_DIGEST: ${{ inputs.image_digest }}", workflow)
        self.assertIn("uses: scaleway/action-scw@2e34a1eb35cf3cac627f24643a101fea269cbd83", workflow)
        self.assertIn("version: v2.66.0", workflow)
        self.assertIn('description: "Immutable codebox-server release tag"', workflow)
        self.assertIn('description: "Expected sha256 image digest"', workflow)
        self.assertNotIn("Optional expected sha256 image digest", workflow)
        self.assertNotIn("if: inputs.image_digest != ''", workflow)
        self.assertIn("bash .github/scripts/verify-codebox-server-image.sh", workflow)
        self.assertNotIn("secrets: inherit", workflow)
        self.assertNotIn('default: "codebox-server-v', workflow)
        for trigger in ("\n  push:", "\n  pull_request:", "\n  schedule:"):
            self.assertNotIn(trigger, workflow)


if __name__ == "__main__":
    unittest.main()
