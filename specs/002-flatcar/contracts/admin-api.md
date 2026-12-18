# Contract deltas: Admin API (operator-facing)

Base: `specs/001-netboot-manager/contracts/admin-api.md`. The envelope, auth and error
reasons are unchanged.

## Profiles (`/api/v1/profiles`)

`Profile` and `ProfileInput` gain these fields (proto `netboot.v1`):

| Field | Profile # | ProfileInput # | Notes |
|---|---|---|---|
| os_family | 22 | 18 | `ubuntu` (default when empty) \| `flatcar`; ignored on update (immutable) |
| release | 23 | 19 | per family (data-model.md). If empty on input, `ubuntu_release` is used (back-compat) |
| flatcar_version | 24 | 20 | optional |
| install_disk | 25 | 21 | flatcar only; default `/dev/sda` |
| butane_extra | 26 | 22 | flatcar only |
| firewall_allow | 27 | 23 | flatcar only; e.g. `["tcp/6443","udp/8472","tcp/30000-32767"]` |

- `ubuntu_release` (Profile 4, ProfileInput 2) stays. On output it is set to `release` for
  Ubuntu profiles and empty for Flatcar profiles. It is marked deprecated in the proto
  comments.
- Validation errors use the existing `PROFILE_INVALID` reason. The field map has entries
  such as `{"packages": "not supported for flatcar"}`,
  `{"butane_extra": "line 3: unknown key 'sytemd'"}` and
  `{"butane_extra": "conflicts with generated /etc/hostname"}`, `{"ssh_authorized_keys": "flatcar requires at least one SSH key"}` and `{"firewall_allow[1]": "must be tcp/PORT or udp/PORT[-PORT]"}`.
- `CloneProfile` gains an optional `os_family` (field 3). When it differs from the
  source, the fields that don't apply to the new family are reset to their defaults.

`POST /api/v1/profiles/{id}/preview`:
- `user_data` holds the Ubuntu YAML (unchanged) or the Flatcar **install config JSON**,
  pretty-printed, with the target config shown decoded inline under
  `storage.files[/opt/netbootd/target.ign]`. Password hashes become `<redacted>` and the
  token becomes `<token>`.
- `cmdline` holds the kernel command line.
- New field `warnings` (repeated string, #3), for example:
  - "machine has no production network; installed OS will use DHCP"
  - "no DNS configured"
  - "machine network_config override is ignored for flatcar"
  - "no stored boot files for channel stable"

## Artifacts (`/api/v1/artifacts`)

`BootArtifact` gains `os_family` (#10), `release` (#11) and `version` (#12). `kind` adds
`flatcar_image` and `signature`.

New RPC:

```proto
rpc FetchFlatcar(FetchFlatcarRequest) returns (FetchFlatcarReply) {
  option (google.api.http) = {post: "/api/v1/artifacts/flatcar:fetch" body: "*"};
}
message FetchFlatcarRequest { string channel = 1; string version = 2; } // version empty = current
message FetchFlatcarReply  { string channel = 1; string version = 2; string state = 3; } // state: accepted | already_present | in_progress
```

- The call is asynchronous. It resolves the version and returns **HTTP 200** (the
  default Kratos status) with the resolved version and `state`, and the download and
  verify run in the background. Progress and the outcome
  are reported as `media_verify` events on the existing SSE stream.
- A second fetch for the same version while one is running returns `state=in_progress`
  and does not start a duplicate.
- The calling operator is recorded as `triggered_by` on the `media_verify` events
  (constitution V).
- Error reasons:
  - `VALIDATION_FAILED`: the channel or version format is invalid.
  - `UPSTREAM_UNAVAILABLE` (new, 502): version resolution failed.
- Requires an authenticated operator. The existing rate limit applies.

Upload (the existing multipart `POST /api/v1/artifacts` handler):
- For `os_family=flatcar` with kind `kernel`, `initrd` or `flatcar_image`, a `signature`
  file part is required, along with the `release` (channel) and `version` fields.
- The server verifies the signature with the configured keyring before storing anything.
- A missing or bad signature returns `400 SIGNATURE_INVALID` (a new reason) and nothing
  is stored. A `media_verify` event is recorded with `triggered_by=upload:<operator>`.
- For `flatcar_image`, the signature is also stored as the `signature` artifact, so the
  mirror can serve it.

Sessions: the `SessionState` enum string gains `verifying`. `GetSession` and the timeline
show `install_report` followed by `verify_report`, the latter with its checks.

`DeleteArtifact` returns `409 ARTIFACT_IN_USE` for Flatcar versions referenced as
described in data-model.md.

## Config (`netbootd.yaml`)

```yaml
boot_files:
  flatcar:
    auto_fetch: true            # fetch at startup
    channels: [stable]          # channels to keep current
    pinned:                     # extra versions to keep; channel selects the download host
      - {channel: stable, version: "4757.2.5"}
    base_url: ""                # default https://{channel}.release.flatcar-linux.net/amd64-usr
    signing_key_file: ""        # default: embedded Flatcar image signing key
boot:
  debug: false                  # adds flatcar.autologin to Flatcar cmdlines
  verify_url: ""                # base URL installed hosts use for /boot/verify; default = external boot URL
  verify_timeout: 30m           # verifying → failed (verify_timeout) after this
  flatcar_install_timeout: 90m  # install-token expiry after the Ignition fetch
```
