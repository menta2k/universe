# Quickstart: Validating the Ubuntu cloud image install

Expected results refer to the spec's success criteria (SC). Routes and messages are in [contracts/](./contracts/).

## 1. Gate before development: boot one hand-built disk

**Needs**: a Proxmox test VM (2 GB memory, 10 GB system disk, 5 GB second disk) that may be erased.

1. Convert the verified image to raw and write it to the VM's disk.
2. Add the seed, packages, firewall and data disk as in research.md R5 to R9. Do this by script, because the script becomes the first version of `install.sh`.
3. Boot once with BIOS (SeaBIOS) and once with UEFI (OVMF), each from a fresh disk.

| Expect | Check |
|---|---|
| boots without the console | login with the SSH key |
| static address, hostname | `ip -br a`, `hostname` |
| disk grew | `df -h /` |
| firewall before the network | `systemd-analyze critical-chain network-pre.target`, `nft list ruleset` |
| `/data` mounted, and locked when the disk is removed | `findmnt /data`; restart without the disk, then `touch /data/x` must fail |
| agent | Proxmox shows the address |
| no errors | `cloud-init status --long`, `systemctl --failed` |

**Stop here if any row fails** and update the research first.

## 2. Automated tests

```sh
cd backend && go test ./...                              # unit
go test -tags integration ./tests/integration/...        # needs Docker
cd ../frontend && npm run test:unit
```

End-to-end (a Linux host with KVM, the environment from `tests/e2e/scripts/netenv-up.sh`):

```sh
cd backend && sudo -E go test -tags e2e -run CloudImage ./tests/e2e/...
```

## 3. By hand, with a running Universe

| Step | Expect |
|---|---|
| Set `boot_files.cloud_image.enabled: true` and restart | the image reaches `ready` on Boot Files |
| Create a profile and a VM with a blank second disk, then provision | `installed`, all checks green, under 10 minutes (SC-001) |
| `dpkg-query -f '.\n' -W \| wc -l` | under 300 (SC-006) |
| Port scan from another machine | only 22 and the profile's ports (SC-008) |
| Write a file to `/data`, provision again | the file is unchanged (SC-009) |
| Tick the wipe flag, provision again | the file is gone and the flag is cleared |
| Put another file system on the second disk, provision | `data_disk_foreign`; both disks unchanged (SC-010) |
| Use a wrong gateway | fails after the verification timeout |
| Enlarge both disks in Proxmox, restart the VM | `/` and `/data` grew |
| Repeat an install without internet access | succeeds (SC-003) |
| Compare previews of existing profiles before and after the upgrade | identical (SC-005) |
