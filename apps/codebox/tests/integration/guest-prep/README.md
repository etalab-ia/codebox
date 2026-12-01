# Containerized guest-prep and Pi integration suite

Exercises the actual embedded Microsandbox guest provisioning scripts
(`apps/codebox/assets/guest-prep.sh`, `pi-guest-prep.sh`,
`browser-guest-nss-trust.sh`) and Go-composed Pi configuration contracts inside
Docker containers built from the exact digest-pinned OCI images declared in
`apps/codebox/internal/codebox/microsandbox.go`.

## Usage

```sh
sh apps/codebox/tests/integration/guest-prep/run.sh
```

Requirements: Docker daemon reachable, Go toolchain, and Node 22+. No KVM,
`libkrun`, or live API keys are required.

## What this proves (and does not prove)

- **Proves:** `guest-prep.sh` and `pi-guest-prep.sh` install the pinned
  OpenCode and Pi npm releases inside the pinned Alpine image, write `0600`
  Pi configs and readiness markers, remain idempotent on re-run, fail closed on
  missing environment variables, and `browser-guest-nss-trust.sh` imports and
  rotates synthetic CAs in Debian NSS (`cert9.db`).
- **Does not prove:** `libkrun` microVM boot, vsock/virtiofs transport, proxy
  TLS interception, or macOS/Windows hypervisor behavior. See
  `docs/qualification-beta.md` and `msb-hardware-qualification.yml` for live
  microVM evidence.
