#!/usr/bin/env python3
"""Verify GitHub workflow Actions are SHA-pinned and container images are digest-pinned."""

from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS_DIR = ROOT / ".github/workflows"
DEPLOY_DIR = ROOT / "deploy"

USES_RE = re.compile(r"^\s*(?:-\s*)?uses:\s*([^\s#]+)")
SHA_PIN_RE = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")
CONTAINER_IMAGE_RE = re.compile(r"^\s*image:\s*['\"]?([^\s'\"#]+)['\"]?")
DOCKERFILE_FROM_RE = re.compile(r"^\s*FROM\s+(?:--platform=\S+\s+)?([^\s]+)(?:\s+AS\s+(\S+))?", re.IGNORECASE)
DIGEST_PIN_RE = re.compile(r"^[^\s@]+@sha256:[0-9a-f]{64}$")


def find_unpinned_workflow_uses(text: str) -> list[str]:
    violations: list[str] = []
    for lineno, line in enumerate(text.splitlines(), 1):
        match = USES_RE.match(line)
        if not match:
            continue
        target = match.group(1).strip("'\"")
        if target.startswith("./"):
            continue
        if not SHA_PIN_RE.match(target):
            violations.append(f"line {lineno}: {target}")
    return violations


def find_unpinned_container_images(text: str) -> list[str]:
    violations: list[str] = []
    in_container_block = False
    container_indent = 0
    for lineno, line in enumerate(text.splitlines(), 1):
        stripped = line.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(line) - len(stripped)
        if in_container_block and indent <= container_indent:
            in_container_block = False
        if stripped.startswith("container:"):
            inline = stripped.split(":", 1)[1].split("#", 1)[0].strip().strip("'\"")
            if inline:
                if not DIGEST_PIN_RE.match(inline) or inline.startswith("ubuntu:20.04"):
                    violations.append(f"line {lineno}: {inline}")
                in_container_block = False
            else:
                in_container_block = True
                container_indent = indent
            continue
        if in_container_block:
            match = CONTAINER_IMAGE_RE.match(line)
            if match:
                image = match.group(1)
                if not DIGEST_PIN_RE.match(image) or image.startswith("ubuntu:20.04"):
                    violations.append(f"line {lineno}: {image}")
    return violations


def find_unpinned_dockerfile_froms(text: str) -> list[str]:
    violations: list[str] = []
    stages: set[str] = set()
    for lineno, line in enumerate(text.splitlines(), 1):
        match = DOCKERFILE_FROM_RE.match(line)
        if not match:
            continue
        image, stage = match.group(1), match.group(2)
        if image.lower() != "scratch" and image.lower() not in stages:
            if not DIGEST_PIN_RE.match(image):
                violations.append(f"line {lineno}: {image}")
        if stage:
            stages.add(stage.lower())
    return violations


class WorkflowAndContainerPinTest(unittest.TestCase):
    def test_all_workflows_pin_external_actions_to_full_commit_shas(self):
        workflows = sorted(WORKFLOWS_DIR.glob("*.yml"))
        self.assertTrue(workflows, "no workflow files found")
        failures = []
        for path in workflows:
            for violation in find_unpinned_workflow_uses(path.read_text()):
                failures.append(f"{path.relative_to(ROOT)}:{violation}")
        self.assertEqual([], failures, "Unpinned GitHub Actions:\n" + "\n".join(failures))

    def test_all_workflow_containers_use_supported_digest_pinned_images(self):
        failures = []
        for path in sorted(WORKFLOWS_DIR.glob("*.yml")):
            for violation in find_unpinned_container_images(path.read_text()):
                failures.append(f"{path.relative_to(ROOT)}:{violation}")
        self.assertEqual([], failures, "Unpinned or EOL workflow containers:\n" + "\n".join(failures))

    def test_all_deploy_dockerfiles_pin_base_images_by_digest(self):
        dockerfiles = sorted(DEPLOY_DIR.rglob("Dockerfile*"))
        self.assertTrue(dockerfiles, "no Dockerfiles found under deploy/")
        failures = []
        for path in dockerfiles:
            for violation in find_unpinned_dockerfile_froms(path.read_text()):
                failures.append(f"{path.relative_to(ROOT)}:{violation}")
        self.assertEqual([], failures, "Unpinned Dockerfile FROM images:\n" + "\n".join(failures))

    def test_validators_reject_floating_tags_and_eol_images(self):
        self.assertEqual(
            ["line 2: docker/login-action@v4"],
            find_unpinned_workflow_uses("steps:\n  - uses: docker/login-action@v4\n  - uses: ./.github/workflows/local.yml\n"),
        )
        self.assertEqual(
            ["line 2: ubuntu:20.04"],
            find_unpinned_container_images("    container:\n      image: ubuntu:20.04\n"),
        )
        self.assertEqual(
            ["line 1: golang:1.26.10"],
            find_unpinned_dockerfile_froms("FROM golang:1.26.10 AS build\nFROM scratch\n"),
        )


if __name__ == "__main__":
    unittest.main()
