# Nebraska for netbootd-installed Flatcar hosts

This recipe runs [Nebraska](https://github.com/flatcar/nebraska), the Flatcar
update server, next to netbootd. netbootd mirrors each Flatcar version's update
payload, checks it against the published `.sha256`, pins its hash, and
publishes it to `boot_files.flatcar.package_dir`. Nebraska serves that
directory read-only and tells hosts which version to install.

## What is and is not authenticated

- **Unauthenticated (hosts must reach them):** the Omaha endpoint
  `/v1/update/` and the package path `/flatcar/`. They serve only public,
  upstream Flatcar content; hosts verify the payload's embedded signature.
- **Authenticated:** the UI and API. The recipe runs Nebraska with
  `-auth-mode=oidc`; there is no `noop` mode. To use GitHub instead, replace the
  `-oidc-*` flags with `-auth-mode=github` and the `-gh-*` flags, each taking
  a `${VAR:?}` value. `make -C backend check-nebraska-recipe` (part of
  `make lint`) rejects noop auth, secrets with a literal or default value, and
  a published Postgres port.

Postgres sits on an internal network with no published port. Its password,
like every other secret, comes from `.env`.

## Setup

1. Configure netbootd:

   ```yaml
   boot_files:
     flatcar:
       update_server_url: http://updates.lan:8000/v1/update/
       package_dir: /var/lib/netbootd/nebraska-packages
       fetch_update_payloads: true   # the default
   ```

2. `cp .env.example .env` and fill in every value:
   - `NEBRASKA_IMAGE`: a released `ghcr.io/flatcar/nebraska` tag;
   - `NEBRASKA_URL`: the URL hosts and operators use (`http://updates.lan:8000`);
   - `NEBRASKA_PACKAGE_DIR`: the same directory as netbootd's `package_dir`;
   - the OIDC issuer, client, roles, session secret and crypt key (generate
     the last two with `openssl rand -hex 32`);
   - the database password.
3. `docker compose up -d`. Compose refuses to start if any value is missing.

Flag names follow Nebraska 2.x; check `nebraska -help` for the image you run.

## Registering a mirrored version

Netbootd writes, for each mirrored version `<v>`:

- `flatcar-amd64-<v>.gz`, the payload (a hard link to netbootd's verified copy);
- `flatcar-amd64-<v>.json`, the values Nebraska's "Add Package" form needs:

  ```json
  { "version": "<v>", "filename": "flatcar-amd64-<v>.gz",
    "size": 123, "hash": "<base64 SHA-1>", "sha256": "<base64 SHA-256>" }
  ```

The same values appear on netbootd's Boot Files page ("Flatcar updates") and
at `GET /api/v1/artifacts/update-packages/<v>`.

In the Nebraska UI (logged in):

1. Open the Flatcar application and choose **Add Package**.
2. Type `Flatcar`, URL `<NEBRASKA_URL>/flatcar/`, then copy filename, version,
   size, hash and SHA-256 from the `.json`.
3. Point the channel your hosts follow (the profile's update group; by default
   the profile's channel, e.g. `stable`) at the new package.

Hosts pick it up on their next update check and reboot inside their profile's
maintenance window.

## Hardening notes

- **TLS.** Nebraska serves plain HTTP. Put a TLS-terminating proxy in front
  of it and set `NEBRASKA_URL` to the `https://` address; otherwise the OIDC
  session cookie and login redirect cross the network unencrypted. Hosts may
  keep using plain HTTP for `/v1/update/` and `/flatcar/`: update_engine
  checks the payload signature itself.
- **Secrets on the command line.** Nebraska takes its OIDC secrets as flags,
  so they are visible to `docker inspect` and in `/proc` on the Docker host.
  Restrict who can use Docker there.
- **Database password.** It is embedded in `NEBRASKA_DB_URL`: use only
  URL-safe characters (letters, digits, `-`, `_`, `.`, `~`).
- **Images.** Pin `NEBRASKA_IMAGE` to a released tag, ideally by digest, and
  consider pinning `postgres:16-alpine` by digest too.
- **`package_dir`.** It should be owned by netbootd's user with mode `0755`,
  and mounted read-only into Nebraska, as in the recipe. Deleting an update
  payload in netbootd leaves its published copy in place (Nebraska packages
  may still point at it); remove `flatcar-amd64-<v>.gz` and `.json` from
  `package_dir` yourself once no channel uses the package.
- `check-recipe.sh` (run by `make -C backend lint`) guards this file against
  common mistakes: noop auth, literal or defaulted secrets, an exposed
  database. It does not see compose overrides or the deployed environment.
