# Contract: Admin API deltas (003-flatcar-lifecycle)

All endpoints use the existing envelope (`{success,data,error}`), auth middleware and rate limit. Validation failures return 422 `VALIDATION_FAILED`, with field metadata keyed by the field names below (indexed as `compose_stacks[n]`).

## Profiles (`profile.proto`)

```proto
// Flatcar lifecycle (003). All empty/false/zero on Ubuntu profiles.
// As implemented: fields 28–36 on Profile (it already used 1–27) and
// 24–32 on ProfileInput, in this order.
string update_source        = 24; // "" (default: internal if configured, else disabled; resolved at render) | internal | public | disabled
string update_group         = 25; // "" = profile channel
string reboot_strategy      = 26; // reboot | off ; "" = reboot
string window_start         = 27; // "Thu 04:00" | "04:00" | ""
string window_length        = 28; // Go duration, "" iff window_start == ""
bool   data_disk_enabled    = 29;
string data_fs              = 30; // ext4 | xfs ; "" = ext4
string compose_version      = 31; // "" = no Compose
repeated string compose_stacks = 32;
```

- Applies to create, update and clone. Cloning to Ubuntu resets all of these fields; cloning to Flatcar keeps them.
- **Field errors:**
  - `update_source`: "internal update server is not configured". Only an explicit `internal` gets this error; `""` never does.
  - `window_start_override` (machine): an invalid format gives a field error. Preview warns "window override ignored: profile has no maintenance window" when the profile sets no window.
  - `window_length`: "required with window_start", "must be between 30m and 168h".
  - `compose_version`: "not mirrored; available: 2.33.1, 2.34.0".
  - `compose_stacks[n]`: "lowercase letters, digits, - and _; 1-63 chars, starting with a letter or digit" (invalid name) or "duplicate".
  - `compose_stacks`: "requires compose_version".
  - Any lifecycle field on an Ubuntu profile: "not supported for ubuntu".
- **Preview:** `warnings` gains:
  - "update source is public: hosts need internet access";
  - "data disk enabled but the sample machine has no data_disk";
  - "machine has data_disk but the profile does not enable it; ignored" (preview with a machine).

## Machines (`machine.proto`)

```proto
// Machine: 14, 15, 16. CreateMachineRequest: data_disk = 9,
// window_start_override = 10. UpdateMachineRequest: optional 8, 9, 10.
// ProvisioningSession: bool data_wipe_requested = 11.
string data_disk              = 14; // /dev/disk/by-id/... or ""
string window_start_override  = 15; // same format as window_start
bool   wipe_data_next_install = 16;
```

- **Setting `wipe_data_next_install` to true:**
  - records `data_wipe_armed` with the operator;
  - is rejected (field error) when `data_disk` is empty.
- **Clearing it:** records nothing; the flag only matters when it is armed.
- **`Provision`:**
  - With a data-disk profile and an empty `data_disk`, it returns 422 on field `data_disk`.
  - With `data_disk` equal to the profile's `install_disk`, it returns 422 on field `data_disk` with "must differ from install_disk".
  - Opening the session consumes the wipe flag (data-model.md).
- **Machine replies:** carry the three fields. Session replies carry `data_wipe_requested`.

## Artifacts (`artifact.proto`)

```proto
rpc FetchCompose(FetchComposeRequest) returns (FetchComposeReply) {
  option (google.api.http) = {post: "/api/v1/artifacts/compose:fetch" body: "*"};
}
message FetchComposeRequest { string version = 1; }
message FetchComposeReply   { string version = 1; string state = 2; string sha256 = 3; }
// state: accepted | already_present | in_progress
rpc DeleteComposePin(ComposePinRequest) returns (google.protobuf.Empty) {
  option (google.api.http) = {delete: "/api/v1/artifacts/compose-pins/{version}"};
}
```

- **FetchCompose** is asynchronous, like FetchFlatcar. Progress and outcome arrive as `media_verify` events with `kind=compose_sysext` and `triggered_by`.
- **FetchCompose errors:**
  - 422 for a bad version format;
  - 502 `UPSTREAM_UNAVAILABLE` when SHA256SUMS cannot be fetched or does not list the image;
  - 400 `SIGNATURE_INVALID` (reused reason, message "hash mismatch") when the image does not match SHA256SUMS or the existing pin.
- **DeleteComposePin:** returns 409 while any profile references the version.
- **GetUpdatePackage** `GET /api/v1/artifacts/update-packages/{version}` → `UpdatePackage {version, channel, url, filename, size, hash (base64 SHA-1), sha256 (base64 SHA-256), published}`: the Nebraska "Add Package" values of a mirrored payload. 404 when the version's payload is not stored. (Added during implementation for the Boot Files "Flatcar updates" group.)
- **FetchFlatcar** (002) also fetches the update payload, checked against its `.sha256` (upstream publishes no `.sig` for it, research R5), when `fetch_update_payloads` is set. The reply is unchanged, and the payload outcome is a separate `media_verify` event with `kind=flatcar_update`.
- **Multipart upload `POST /api/v1/artifacts`:**
  - `kind=flatcar_update` requires `release` (channel), `version` and `sha256`. It is checked against that hash and the pin, like Compose.
  - `kind=compose_sysext` requires `version` and `sha256`; the upload is rejected if the computed hash differs. With no pin yet, the upload creates the pin (`source=uploaded`); otherwise it must match the pin.
- **List:** artifact replies include `kind`, `version`, and `sha256` for Compose images. The new kinds group under "Flatcar updates" and "Compose" in the UI.
