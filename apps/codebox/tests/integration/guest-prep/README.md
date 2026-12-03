# Containerized guest-prep and Pi integration suite

Exercises the actual embedded Microsandbox guest provisioning scripts
(`apps/codebox/assets/guest-prep.sh`, `pi-guest-prep.sh`,
`browser-guest-prep.sh`, `browser-guest-nss-trust.sh`) and Go-composed Pi
configuration contracts inside offline (`--network=none`) Docker containers
built from the exact digest-pinned prebaked OCI images declared in
`apps/codebox/internal/codebox/microsandbox.go`.

## Usage

```sh
sh apps/codebox/tests/integration/guest-prep/run.sh
```

Requirements: Docker daemon reachable, Go toolchain, and Node 22+. No KVM,
`libkrun`, or live API keys are required.

## What this proves (and does not prove)

- **Proves:** `guest-prep.sh`, `pi-guest-prep.sh`, and `browser-guest-prep.sh`
  complete cold guest readiness offline (`--network=none`, zero `apk`/`apt`/
  `curl`/`npm` calls) against the prebaked standard and browser GHCR images,
  write `0600` Pi configs and readiness markers, remain idempotent on re-run,
  fail closed on missing environment variables, and `browser-guest-nss-trust.sh`
  imports and rotates synthetic CAs in Debian NSS (`cert9.db`) using prebaked
  `libnss3-tools`/`openssl`.
- **Does not prove:** `libkrun` microVM boot, vsock/virtiofs transport, proxy
  TLS interception, or macOS/Windows hypervisor behavior. See
  `docs/qualification-beta.md` and `msb-hardware-qualification.yml` for live
  microVM evidence.
