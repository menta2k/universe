# Quickstart: validating 003-flatcar-lifecycle

You need the 002 quickstart environment, plus the following.

## Prerequisites

- **QEMU, KVM and bridges**: the KVM-capable host and `netenv-up.sh` bridges from 002.
- **Config**: `netbootd.yaml` with:
  - `boot_files.flatcar.update_server_url: http://<host>:8000/v1/update/`
  - `boot_files.flatcar.package_dir: /var/lib/netbootd/nebraska-packages`
  - `boot_files.compose.versions: ["5.8.1"]`
  - `boot_files.compose.auto_fetch: true`
- **Nebraska**: started from `deploy/nebraska/` (`docker compose up -d`), sharing `package_dir`:
  1. Copy `.env.example` to `.env`.
  2. Fill in the OIDC or GitHub client settings and the database password. Compose refuses to start if any is missing.
  3. Log in to the Nebraska UI to register packages.

## 1. Mirror verification (US2, US3)

1. Run `POST /api/v1/artifacts/flatcar:fetch {"channel":"stable"}`.
   - **Expect:** `media_verify` events for the install set (002) and for `kind=flatcar_update`.
   - **Expect:** `package_dir` contains `flatcar-amd64-<v>.gz` and its `.json`.
2. Run `POST /api/v1/artifacts/compose:fetch {"version":"5.8.1"}`.
   - **Expect:** a `media_verify ok` event, a pin row, and the "Compose" group on the Boot Files page.
3. Upload a modified Compose image with a wrong `sha256`.
   - **Expect:** 400 "hash mismatch", and nothing stored.

## 2. Data disk survives reinstall (US1, SC-001/SC-002)

1. Create a Flatcar profile with:
   - `data_disk_enabled: true`, `compose_version: 5.8.1`, `compose_stacks: [web]`;
   - `update_source: internal`, `window_start: "<now+10m HH:MM>"`, `window_length: 1h`.
2. Create a machine with `data_disk: /dev/disk/by-id/virtio-DATA0`. Boot it with `boot-vm.sh --disk os.img:OS0 --disk data.img:DATA0 --prod-mac …`.
   - **Expect:** the session reaches `completed`.
   - **Expect:** `verify_report` includes `data_disk_mounted`, `docker_on_data_disk`, `compose_available` and `update_conf`, all ok.
3. On the host:
   - put a `compose.yaml` (an nginx service) in `/var/lib/apps/web/`;
   - write `/var/lib/apps/marker`;
   - `docker pull` an image;
   - reboot.
   - **Expect:** `netbootd-compose@web` is active and the container is running.
4. Reprovision without the wipe flag.
   - **Expect:** a fresh OS disk, and the marker, image and stack all intact (compare hashes).
5. Set `wipe_data_next_install` (confirm in the UI), then reprovision.
   - **Expect:** the flag is cleared on the machine, `data_wipe_consumed` is recorded, and the data disk is empty after install.
6. Format `data.img` as xfs with label `backup` (the profile says ext4), then reprovision without the flag.
   - **Expect:** `failed` with `reason=data_disk_foreign`, `found` contains `xfs`, and both images are unmodified (same hashes).

## 3. Updates in a window (US2, SC-003)

1. Mirror a newer stable version, register it in Nebraska from the `.json` values, and assign it to the `stable` channel.
2. **Expect:**
   - the host downloads the update (`update_engine_client -status` shows `UPDATE_STATUS_UPDATED_NEED_REBOOT`);
   - it does not reboot before the window opens, and reboots inside it;
   - after the reboot, `/etc/os-release` shows the new version, and Compose 5.8.1 and the `web` stack are back.
3. A profile with `update_source: disabled` never downloads.

## 4. Regression (SC-008)

- `go test ./...` passes.
- The Ubuntu goldens are unchanged.
- The 002 Flatcar goldens differ only by `/etc/flatcar/update.conf`.
- The 002 e2e passes.
