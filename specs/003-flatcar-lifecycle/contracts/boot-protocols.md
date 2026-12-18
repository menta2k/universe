# Contract: Boot-path deltas (003-flatcar-lifecycle)

The 002 contract still applies; this document adds to it. All routes stay on the plain-HTTP boot listener.

## 1. New route: Compose sysext image

`GET|HEAD /boot/sysext/compose/{version}`

- `{version}` must match `^[0-9]+\.[0-9]+\.[0-9]+$` and have a stored `compose_sysext` artifact whose hash matches its pin. Otherwise the route returns 404, with no detail.
- There is no token. The content is a public upstream image, and the host's integrity check is Ignition `verification.hash: sha256-<pin>`.
- Supports `Range`/`HEAD` (`http.ServeContent`) and returns `Content-Type: application/octet-stream`. Each request records a `file_served` event with `kind=compose_sysext`.

## 2. Install config (stage 1) additions

### Preflight

`install.sh` gains a preflight that runs **before** `flatcar-install`, only when `data_disk_enabled`.

- **Inputs** (rendered, quoted with `shq`): `DATA_DISK`, `DATA_FS`, `DATA_WIPE` (0/1), and `INSTALL_DISK` (existing).
- **Outcomes:**

| Condition | Action | Report |
|---|---|---|
| `DATA_DISK` missing | fail | `status=failed reason=data_disk_missing found=<path>` |
| `readlink -f DATA_DISK` = `readlink -f INSTALL_DISK` | fail | `reason=data_disk_same_as_install` |
| `wipefs`/`lsblk` missing or failing (fail closed; T067) | fail | `reason=data_disk_probe_failed` |
| path is not a whole disk (first `lsblk` row not `TYPE="disk"`; T067) | fail | `reason=data_disk_not_a_disk found=type=<t>` |
| blank | continue | — |
| netbootd layout (GPT with a single partition `nb-data`, fs `DATA_FS` labelled `nb-data`) | continue (reuse) | — |
| anything else, and `DATA_WIPE=0` | fail | `reason=data_disk_foreign found=<summary>` |
| anything else, and `DATA_WIPE=1` | continue (Ignition wipes on first boot) | — |

- **Failure report:** a POST to the existing `/boot/report/{token}` form with `status=failed`, `reason=…`, `found=…` and `log_tail`. The server stores `reason` and `found` in the `install_report` event detail and in the session failure evidence.
- `found` is sanitised to at most 200 characters from `[A-Za-z0-9 ._:=/-]`.

## 3. Target config (stage 2) additions

- **Always (Flatcar):** `/etc/flatcar/update.conf` (research R4).
- **When `data_disk_enabled`:**
  - `storage.disks` and `filesystems` (R2);
  - the mount units `var-mnt-data.mount` (from `with_mount_unit`), `var-lib-docker.mount`, `var-lib-containerd.mount` and `var-lib-apps.mount`;
  - `netbootd-data-dirs.service`;
  - `docker.service.d/10-netbootd-data.conf` and `containerd.service.d/10-netbootd-data.conf`;
  - `wipe_table` and `wipe_filesystem` are true **only** when the session's `data_wipe_requested` is set.
- **When `compose_version` is set:**
  - file `/opt/extensions/docker-compose/docker-compose-<v>-x86-64.raw`, mode 0644, with `contents.source: <boot>/boot/sysext/compose/<v>` and `verification.hash: sha256-<pin>`;
  - link `/etc/extensions/docker-compose.raw`.
- **When `compose_stacks` is non-empty:** the template `netbootd-compose@.service` (R7), plus one enabled instance per stack.

## 4. Verify report additions

The verify request body is unchanged in shape (`{"checks":[{name,ok,detail}]}`). The required check names grow as described in data-model.md, under "Required verify checks". A report that is missing a required check is `verify_malformed`, as in 002. The `detail` value of each new check:

- `data_disk_mounted`: `source=<dev> parent=<disk> root=<disk>`
- `docker_on_data_disk`: `docker=<source> containerd=<source>`
- `compose_available`: `version=<x.y.z>` or `error=<msg>`
- `update_conf`: `group=<g> server=<s|disabled|default> locksmithd=<active|inactive>`

## 5. Nebraska package directory (filesystem contract, not HTTP)

`<package_dir>/flatcar-amd64-<version>.gz`, plus `flatcar-amd64-<version>.json`:

```json
{"version":"4757.2.5","url":"<nebraska-url>/flatcar/","filename":"flatcar-amd64-4757.2.5.gz",
 "size":123456789,"hash":"<base64 sha1>","sha256":"<base64 sha256>","channel":"stable"}
```

Both files are written atomically: written to a temp file, then renamed into place. netbootd never deletes files from `package_dir`.
