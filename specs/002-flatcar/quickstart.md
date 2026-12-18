# Quickstart: validate Flatcar installs end to end

Prerequisites are the same as `specs/001-netboot-manager/quickstart.md`: the dev stack
(Postgres, Valkey, netbootd), the e2e network from `backend/tests/e2e/scripts/netenv-up.sh`,
and QEMU/KVM. The host also needs outbound HTTPS to `*.release.flatcar-linux.net` the
first time (or a `base_url` mirror).

## 1. Fetch and verify boot files (US3)

1. Set `boot_files.flatcar.auto_fetch: true` and `channels: [stable]` in `backend/configs/netbootd.example.yaml`, then start netbootd.
2. Expected:
   - a `media_verify ok` event for each of the four files;
   - `GET /api/v1/artifacts` lists kernel, initrd, flatcar_image and signature with
     `os_family=flatcar`, `release=stable`, and a concrete `version`.
3. Negative test: point `base_url` at the fake release server from the fetcher tests
   (`go test ./internal/netboot/bootfiles -run TestFlatcarFetch_BadSignature`). Expected:
   nothing is stored and a `media_verify error` event is recorded.
4. Manual upload: `deploy/scripts/upload-boot-files.sh --flatcar <version> <dir>` with
   a corrupted image. Expected: `400 SIGNATURE_INVALID` and nothing stored. Without a
   `.sig`: `400`.
5. Check the mirror:

   ```sh
   curl -I {boot}/boot/flatcar/{version}/flatcar_production_image.bin.bz2
   ```

   Expected: `200` with Content-Length.

## 2. Profile management (US2)

1. Create a profile with `POST /api/v1/profiles`:
   - `os_family=flatcar`, `release=stable`, `install_disk=/dev/vda`;
   - one SSH key and no Ubuntu fields.

   Expected: `200`.
2. Send the same request with `packages: ["vim"]`. Expected: `400 PROFILE_INVALID` with
   field `packages`.
3. Send it with no SSH keys and only a password. Expected: `400`, field
   `ssh_authorized_keys`. Then send `firewall_allow: ["http/80"]`. Expected: `400`, field
   `firewall_allow[0]`.
4. Send `butane_extra` containing `storage.files` for `/etc/hostname`. Expected: `400`, a
   conflict on field `butane_extra`.
5. `POST /api/v1/profiles/{id}/preview` with a machine that has a production network.
   Expected:
   - Ignition 3.4.0 JSON with `netbootd-install.service`;
   - the target config contains `00-netbootd-prod.network` with the machine's address;
   - the target config contains `sshd_config` with `PasswordAuthentication no`, the
     nftables rules, and `netbootd-verify.service`;
   - no password hash or token appears.
6. Run the Ubuntu regression check: `go test ./internal/netboot/autoinstall/...`. The
   golden outputs are unchanged (SC-002).
7. In the web UI, choose **Profiles → New → OS: Flatcar**. Only the Flatcar fields show,
   and the preview drawer shows the JSON (SC-006).

## 3. Unattended install on a VM (US1)

Run the e2e test:

```sh
cd backend
NETBOOT_E2E=1 E2E_OS=flatcar E2E_VM_MEM=3072 go test ./tests/e2e -run TestFlatcarInstall -timeout 20m
```

The test does the following:
1. Creates a profile (flatcar/stable, `/dev/vda`, a test SSH key) and a machine with
   `install_network {address: 192.0.2.50/24, gateway: 192.0.2.1}` on a second NIC.
2. Starts a session.
3. Boots a 2-NIC VM with no default route to the internet.

Expected:
- Session events: `ipxe_script ok` → `file_served` (kernel, initrd) → `seed_served ok` →
  `file_served` (image, sig) → `install_report ok` → session **`verifying`** → after
  reboot, `verify_report ok` (all checks plus the SSH probe) → session `completed`,
  machine `installed`.
- The VM reboots from disk, and `ssh core@192.0.2.50 -i testkey hostname` prints the machine name.
- Netbooting again gets `#!ipxe exit` (local boot), both while `verifying` and after.
- Hardening:
  - `ssh -o PreferredAuthentications=password core@192.0.2.50` is refused;
  - `ssh … sudo nft list table inet netbootd` shows input `policy drop`;
  - `nc -zv 192.0.2.50 8080` times out (the port is not in `firewall_allow`).
- Run under 10 minutes (SC-001), with the VM offline the whole time (SC-003).

Verification failure path: block the VM's route to `verify_url`. Expected: the session
stays `verifying`, then becomes `failed` with reason `verify_timeout` after
`boot.verify_timeout` (set it to 3m in the test).

Install failure path: the same test with `install_disk=/dev/sdz`. Expected: the report says
`failed`, the session is `failed`, and the `log_tail` contains the flatcar-install error
(SC-005).
