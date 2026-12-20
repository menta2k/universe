# Validation Report: 004-ubuntu-cloud-image

## Baseline before any change (T004, 2026-12-20)

| Check | Result |
|---|---|
| `go build ./...`, `go vet ./...` | pass |
| `go test ./...`, integration tests included | pass |
| `npx vitest run` | 209 of 209 pass |
| Go coverage per package, as printed by `go test` | biz 79.6%, conf 92.9%, autoinstall 85.7%, bootfiles 85.5%, bootsrv 61.3%, ignition 96.3%, service 12.8% |

The per-package numbers leave out what the integration tests cover in other packages.

With several frontend test workers on a busy machine, 74 frontend tests timed out. With one worker all pass.

## Boot test (T001, T002)

| Part | Result |
|---|---|
| `boot-test.sh`: shellcheck | clean |
| Disk build, run for real in a container | pass: 291 packages, valid cloud-init files, clean file systems |
| VM steps, run with stand-in Proxmox commands | pass, including a failing check and wrong input; no other VM touched |
| **Real VMs on Proxmox, BIOS and UEFI (T002)** | **not run yet** |

## Phases 4 and 5 (profiles, image mirror), 2026-12-20

| Check | Result |
|---|---|
| Seed and network files against cloud-init in the image (5 variants) | valid, and rendered to the expected netplan |
| Real mirror with the embedded keys (`UBUNTU_LIVE=1 go test ./internal/netboot/bootfiles -run TestRealUbuntuMirror`) | image 20261211 and 7 packages fetched; stored file 208 MB |
| Converted disk against a separately converted copy of 20261211 | same SHA-256 |
| Go unit tests, including the SC-005 baseline | pass |
| Integration suite | pass |
| Frontend: type check, lint of changed files, unit tests | pass |
| `govulncheck` | found GO-2026-6865 in `klauspost/compress` 1.18.5, which this feature now calls; upgraded to 1.20.5, no finding left in the two added modules. Findings remain in Go 1.26.5 and in modules whose versions this feature did not change (grpc, x/net, x/crypto, x/text, otel/trace, go-archive) |

Not tested: starting the image as a real VM (T002), and the browser end-to-end suite.
