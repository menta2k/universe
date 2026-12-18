# Validation Report: 002-flatcar

**Date**: 2026-12-18 · **Branch**: `002-flatcar` (uncommitted working tree)

## Automated results

| Check | Result |
|---|---|
| `make -C backend test` (unit + integration, `-race`, testcontainers Postgres/Valkey) | pass |
| Backend coverage (`coverage-check`, merged GOCOVERDIR) | 83.0% total (≥80%) |
| `internal/netboot/ignition` coverage | 93.8% (≥90%) |
| `make -C backend lint` (golangci-lint) | 0 issues |
| Frontend `npx vitest run` | 131/131 pass |
| Frontend `npm run coverage` | 90.6% statements |
| `npm run lint`, `npx vue-tsc --noEmit` | clean |
| File size (<800 lines) | all files pass |
| Function size (<50 lines) | new/changed functions pass. Two older wiring functions in `cmd/netbootd/app.go` (`newApp`, `start`) were already over 50 lines; the Flatcar wiring was put in separate helpers (`newFlatcarFetcher`, `ensureFlatcar`). |

`prettier --check` still flags ten frontend files. None of them was made unformatted by this work: eight are untouched and already fail at HEAD, and `DashboardPage.vue` and `SessionsPage.vue` already failed at HEAD before their small 002 edits.

## Not run in this environment

This host has no `/dev/kvm`, no QEMU and no passwordless sudo. These tests are written but were **not run**:

- T045 `backend/tests/e2e/flatcar_install_test.go`: Flatcar QEMU install, the two-disk U4 case and verify timeout. Run it with `NETBOOT_E2E=1`.
- T051 `frontend/tests/e2e/flatcar-profile.spec.ts`: needs the running stack.
- The Ubuntu e2e regression (`backend/tests/e2e/install_test.go`).
- The quickstart.md manual walkthrough.

Run these on a KVM-capable host before merging, and record the results here.

## Security review (T070)

There are no CRITICAL or HIGH findings. Fixed during review:

- `butane_extra` could bypass the netbootd settings. It is now rejected when it:
  - uses `ignition.config.merge/replace`;
  - defines `storage.disks/raid/filesystems/luks`;
  - writes any file under `/etc/ssh/`, `/etc/systemd/network/`, `/etc/netbootd/` or `/var/lib/netbootd/`;
  - writes netbootd, nftables or sshd unit drop-ins.
- The verify token was in a world-readable unit drop-in. It moved to a `0600` file, `/etc/netbootd/verify.env`, which is removed after verification.
- Artifact writes were in place. They now go to a temp file and are renamed into place, and writers of the same file are serialised (upload vs. fetch), so a file being served is never truncated.
- The install report body is capped at 256 KiB and `log_tail` at 64 KiB.
- Boot responses set `X-Content-Type-Options: nosniff`.

## Follow-ups (accepted risks / open issues)

1. **The boot listener is unauthenticated.** Anyone on the provisioning LAN who knows the MAC of a machine with an open session can get an install token. With it they can:
   - read the Ignition config, including the profile's **persistent** password hash and the verify token;
   - forge `report` and `verify` calls, marking a session completed or failed.

   The Ubuntu path has the same exposure. This is the existing trust model (plan Complexity Tracking). Options:
   - bind tokens to the source IP of the first boot request;
   - use a per-session throwaway password hash;
   - serve the boot listener over HTTPS with client binding.

   Track these together with the Ubuntu gap below.
2. **Ubuntu lacks the Flatcar checks.** Ubuntu installs have no first-boot verification and no default firewall hardening. Add the same `verifying` phase and hardening for Ubuntu.
3. **No HTTPS on the boot listener.** It is plain HTTP by design for iPXE (plan Complexity Tracking).
4. **Downgrade.** A valid Flatcar signature proves the file is a genuine Flatcar build, but not which version it is. A malicious mirror or upload could store an older signed image under a newer version label. Consider checking the version embedded in the signed image.
5. **Minor.**
   - Two concurrent first Ignition fetches can each issue a verify token. One is orphaned until its TTL expires.
   - Concurrent fetches of different versions are not bounded.
   - Upstream error text, including URLs, is returned to the admin API.
