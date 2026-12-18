# Contract deltas: Boot-Path Protocols (machine-facing)

Base: `specs/001-netboot-manager/contracts/boot-protocols.md`. DHCP and TFTP are
unchanged. All new routes are on the boot HTTP listener (`:8082`, plain HTTP).

## §3.1 `GET /boot/ipxe/{mac}`: dispatch on profile.os_family

For an Ubuntu profile, the response is unchanged and byte-identical to 001.

For a Flatcar profile with an active session:

```text
#!ipxe
kernel {boot}/boot/file/flatcar-{version}/kernel initrd=initrd flatcar.first_boot=1 ignition.config.url={boot}/boot/ignition/{token} console=tty0 console=ttyS0 [flatcar.autologin] {kernel_cmdline_extra}
initrd {boot}/boot/file/flatcar-{version}/initrd
boot
```

- `{version}` is resolved per research R8 and stored in the token payload.
- `flatcar.autologin` is only included when the daemon has `boot.debug: true`.
- NFS-root and ISO-serving settings are ignored (FR-020).
- If boot files are missing, the response is `#!ipxe` / `echo netbootd: missing Flatcar boot files ({channel})` / `sleep 30` / `exit`. The event recorded is `ipxe_script/error`, `reason=missing_boot_files`.

## §3.2 `GET /boot/file/{key}/{kind}`: key generalized

`{key}` is an Ubuntu codename (unchanged) or `flatcar-{version}`. `{kind}` is `kernel`
or `initrd`. Content-Length is set. A missing key or kind returns 404 and records
`file_served/error`.

## §3.3 `GET /boot/ignition/{token}` (new)

- `200 application/vnd.coreos.ignition+json`: the install config (Ignition 3.4.0) for the
  session. It is rendered fresh on each request and never cached or stored.
- `403`: the token is invalid or expired. Records `seed_served/denied`.
- `404`: the session is gone.
- `500`: a render or translate error. The body is never partial (FR-013). Records
  `seed_served/error` with the reason, never the credentials.
- The token is **not** burned on fetch. Ignition may retry. It is burned by the report
  (§3.5).
- The first successful fetch sets `sessions.install_started_at` (retries leave it unchanged). From then on the session is timed by `flatcar_install_timeout` instead of the stale-session timeout (research R14).
- A successful fetch extends the install token's expiry to `boot.flatcar_install_timeout`
  (default 90m). The first render issues the session's verify token (research R12), and
  retries reuse it.

Install config content (normative):
- `systemd.units[netbootd-install.service]`: enabled, oneshot, `After/Wants=network-online.target`, `ExecStart=/opt/netbootd/install.sh`.
- `storage.files[/opt/netbootd/install.sh]`, mode 0700. It does the following:
  - detects PROD NIC (research R5) and substitutes the MAC into the target config;
  - computes the install disk's stable identity (`wwn:`, `serial:` or `path:`, research R13) and substitutes it for `__ROOT_DISK_ID__` in the target config; if it can't determine one, it reports `failed`;
  - runs `flatcar-install -d {install_disk} -V {version} -b {boot}/boot/flatcar -i /opt/netbootd/target.ign`;
  - runs `udevadm settle`;
  - on success, runs `curl --retry 5 -fsS -X POST -d status=ok {boot}/boot/report/{token}` and then `systemctl reboot`;
  - on any error, its trap POSTs `status=failed` plus `log_tail` (`journalctl -u netbootd-install -n 200`), and does not reboot.
- `storage.files[/opt/netbootd/target.ign]`, mode 0600: the target config (Ignition 3.4.0). It contains:
  - users, SSH keys, the password hash and `/etc/hostname`;
  - networkd units (R5);
  - **hardening (R11)**: `/etc/ssh/sshd_config` (public key only, no root login), and
    `/var/lib/nftables/rules-save` (`inet netbootd`, input policy drop, allowing lo,
    established, ICMP, tcp/22 and `firewall_allow`), with `nftables.service` enabled;
  - **verification (R12)**: `/opt/netbootd/verify.sh` (mode 0700) and
    `netbootd-verify.service` (enabled, oneshot, first boot only), carrying the verify
    URL and token;
  - an optional `ignition.config.merge` of `butane_extra`.

## §3.4 `GET|HEAD /boot/flatcar/{version}/{file}` (new)

This is the mirror for `flatcar-install -b`. `{file}` must be one of
`flatcar_production_image.bin.bz2` or `flatcar_production_image.bin.bz2.sig`. Anything
else returns 404. Served with `http.ServeContent` (Range, HEAD, Content-Length). Records
`file_served`. No token is needed, the same as `/boot/file`. These are public,
signed upstream images.

## §3.5 `POST /boot/report/{token}`: unchanged form; Flatcar outcome differs

Form fields: `status` (`ok`|`failed`) and `log_tail`. The install token is invalidated
after either status.
- **Ubuntu**: `ok` gives `completed`, as before.
- **Flatcar**: `ok` gives session `verifying` (the machine stays `installing`). `failed`
  gives `failed`.

## §3.6 `POST /boot/verify/{token}` (new, Flatcar)

- Request: `Content-Type: application/json`, body at most 16 KiB:
  `{"checks":[{"name":"ssh_listening","ok":true,"detail":""}, ...]}`. The required check
  names are `ssh_listening`, `firewall_active`, `networkd_active`, `root_disk` and
  `hostname`. `prod_address` is also required when the machine has a production network.
- Responses:
  - `204`: accepted (whether the outcome is pass or fail).
  - `400`: malformed JSON, or a required check is missing. The session fails with reason
    `verify_malformed`.
  - `403`: the token is invalid, expired, or not a verify token.
  - `409`: the session is not in `verifying`.
- Server actions:
  - Record a `verify_report` event.
  - TCP-connect to port 22 on the production address (or the request's source IP), with
    a 5s timeout.
  - If every check and the probe pass, the session becomes `completed` and the machine
    `installed`. Otherwise both become `failed`, with evidence of the failing check
    names, their details, and the probe result.
  - The token is burned.
- Sweeper: a `verifying` session older than `boot.verify_timeout` (default 30m) becomes
  `failed` with reason `verify_timeout`.
- `root_disk` passes when the identity of the disk holding `/` equals the identity
  recorded at install time. Its `detail` carries both values.
