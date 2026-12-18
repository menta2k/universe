# Nebraska for netbootd-installed Flatcar hosts

[Nebraska](https://github.com/flatcar/nebraska) is the Flatcar update server.
netbootd mirrors each Flatcar version's update payload, checks it against the
published `.sha256`, pins its hash, and publishes it to
`boot_files.flatcar.package_dir`. Nebraska serves that directory and tells
hosts which version to install.

The full walkthrough (OIDC client, configuration, registering versions,
profiles, checks, troubleshooting) is [`docs/nebraska.md`](../../docs/nebraska.md).

Two ways to run it, both written for **Nebraska 4.x** (tested with 4.0.3):

| netbootd runs from | Use |
|---|---|
| `deploy/docker-compose.prod.yml` | `deploy/docker-compose.nebraska.yml`, layered on the prod file (below) |
| anything else (the nfpm package, another host) | this directory's `compose.yaml` |

## What is and is not authenticated

- **Unauthenticated (hosts must reach them):** the Omaha endpoint
  `/v1/update/` and the package path `/flatcar/`. They serve only public,
  upstream Flatcar content; hosts verify the payload's embedded signature.
- **Authenticated:** the UI and API, with `-auth-mode=oidc`; there is no
  `noop` mode. Nebraska 4.x logs in from the browser (authorization code with
  PKCE), so the OIDC client is a **public** client with no secret:
  - redirect URI `<NEBRASKA_URL>/auth/callback`, web origin `<NEBRASKA_URL>`;
  - the provider must put `NEBRASKA_OIDC_AUDIENCE` in the `aud` claim of the
    access tokens (Keycloak: an audience mapper; Dex: the client ID);
  - the roles named in `NEBRASKA_OIDC_ADMIN_ROLES` / `_VIEWER_ROLES` must
    appear at `NEBRASKA_OIDC_ROLES_PATH` (default `roles`) in the token.

  See Nebraska's
  [OIDC migration guide](https://github.com/flatcar/nebraska/blob/main/docs/oidc-migration-guide.md).
  To use GitHub instead, replace the `-oidc-*` flags with `-auth-mode=github`
  and the `-gh-*` flags, each taking a `${VAR:?}` value.
- `make -C backend check-nebraska-recipe` (part of `make lint`) checks both
  compose files: no noop auth, no secret with a literal or default value, and
  a database that publishes no port and joins only internal networks.

Nebraska's Postgres has no published port. Nebraska reaches it on an
internal network; a second network carries the published port and OIDC
discovery (Nebraska fetches the issuer's configuration at startup and exits
if it cannot).

## With the prod deployment (`deploy/docker-compose.nebraska.yml`)

Needs Docker Engine 26+. netbootd publishes into the `nebraska` directory of
its own `artifacts` volume, as hard links (no second copy of each payload),
and Nebraska mounts only that directory. A one-shot `nebraska-init` service
creates it owned by Nebraska's user (`nobody`): Nebraska 4.x refuses to start
unless it can create files in its packages path.

1. `cp deploy/.env.example deploy/.env` and fill in every value: the image
   (e.g. `ghcr.io/flatcar/nebraska:4.0.3`, better pinned by digest), the URL
   hosts and browsers use (`http://netboot.lan:8000`), the published port, and
   the OIDC settings above.
2. The database password, as a Docker secret (URL-safe, readable by the
   containers):

   ```sh
   install -d -m 0700 deploy/secrets
   openssl rand -hex 32 > deploy/secrets/nebraska_db_password
   chmod 0644 deploy/secrets/nebraska_db_password
   ```

3. In `deploy/netbootd.yaml`:

   ```yaml
   boot_files:
     flatcar:
       update_server_url: http://netboot.lan:8000/v1/update/   # <NEBRASKA_URL>/v1/update/
       package_dir: /var/lib/netbootd/artifacts/nebraska
       fetch_update_payloads: true   # the default
   ```

4. Start everything:

   ```sh
   docker compose -f deploy/docker-compose.prod.yml \
     -f deploy/docker-compose.nebraska.yml up -d --build
   ```

   Compose refuses to start if a value is missing. Without the second `-f`,
   the prod deployment runs exactly as before.

## Standalone (`deploy/nebraska/compose.yaml`)

1. Configure netbootd with `update_server_url` (as above) and a `package_dir`
   that this host can mount, e.g. `/var/lib/netbootd/nebraska-packages`. Make
   it writable by netbootd and by uid 65534 (Nebraska's startup check):
   `install -d -o root -g 65534 -m 2775 <dir>`. Keep root as the owner. The
   packaged systemd unit runs netbootd as root but without `CAP_DAC_OVERRIDE`,
   so it can write only to directories that root owns.
2. `cp .env.example .env` in this directory and fill in every value;
   `NEBRASKA_PACKAGE_DIR` is that same directory, and the database password
   must be URL-safe (`openssl rand -hex 32`).
3. `docker compose up -d`.

## Registering a mirrored version

Netbootd writes, for each mirrored version `<v>`:

- `flatcar-amd64-<v>.gz`, the payload (a hard link to netbootd's verified copy,
  or a copy when `package_dir` is on another filesystem);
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
- **Database password.** Nebraska takes it inside `NEBRASKA_DB_URL`, so use
  only URL-safe characters (letters, digits, `-`, `_`, `.`, `~`). With the
  prod override it is read from the Docker secret when the container starts,
  so it does not appear in `docker inspect`; the standalone recipe passes it
  through `.env`.
- **Images.** Pin `NEBRASKA_IMAGE` to a released tag, ideally by digest, and
  consider pinning `postgres:16-alpine` by digest too.
- **`package_dir`.** Nebraska 4.x must be able to write to it (startup
  check), so it is owned by uid 65534 with mode `0755`; netbootd writes as
  root (the prod image) and publishes with temp-name-and-rename, so a planted
  symlink is replaced, never followed. Deleting an update
  payload in netbootd leaves its published copy in place (Nebraska packages
  may still point at it); remove `flatcar-amd64-<v>.gz` and `.json` from
  `package_dir` yourself once no channel uses the package.
- `check-recipe.sh` (run by `make -C backend lint`) guards this file against
  common mistakes: noop auth, literal or defaulted secrets, an exposed
  database. It does not see other overrides or the deployed environment.
