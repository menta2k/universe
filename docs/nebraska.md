# Flatcar OS updates with Nebraska (Docker)

This guide installs [Nebraska](https://github.com/flatcar/nebraska), the
Flatcar update server, next to a netbootd that runs from
`deploy/docker-compose.prod.yml`. It then connects the two, so that every
Flatcar host netbootd installs updates from your own server, inside its
maintenance window.

It is written for **Nebraska 4.x** (tested with 4.0.3). If netbootd does not
run in Docker (the nfpm package, or another host), use the standalone recipe
in [`deploy/nebraska/`](../deploy/nebraska/README.md) and follow steps 2, 5,
7 and later here. To install everything on a new VM without Docker, see
[`install-proxmox.md`](install-proxmox.md).

## How it fits together

```
                 netbootd (host network)                     Nebraska (bridge)
 upstream ──► mirror + verify payload ──► artifacts volume ──► /packages (subpath "nebraska")
 Flatcar      (.sha256 check, SHA-256 pin)   └ nebraska/flatcar-amd64-<v>.gz + .json
                                                               │
 Flatcar host ── update_engine ── Omaha check ──► <NEBRASKA_URL>/v1/update/
              ◄─ "update to <v>, from <NEBRASKA_URL>/flatcar/flatcar-amd64-<v>.gz"
              ── locksmithd reboots inside the profile's maintenance window
```

- **netbootd** mirrors each Flatcar version's update payload with the install
  images. It checks the payload against the published `.sha256`, pins its
  hash, and publishes it, with a `.json` of its package values, into the
  package directory.
- **Nebraska** serves that directory at `/flatcar/` and answers the hosts'
  update checks at `/v1/update/`. Which version a channel offers is your
  decision, made in Nebraska's UI.
- **Hosts** get `/etc/flatcar/update.conf` from netbootd at install time:
  the server, the group (channel) and the reboot window. `update_engine`
  verifies the payload's signature before it installs anything.

## 1. Prerequisites

- netbootd deployed with `deploy/docker-compose.prod.yml`, and Flatcar
  profiles working.
- Docker Engine **26 or later** and Docker Compose v2.23 or later, which are
  needed for volume `subpath`. Check with `docker version` and
  `docker compose version`.
- An **OIDC provider** (Keycloak, Dex, Okta, Auth0, Azure AD, …) for the
  Nebraska UI. Nebraska has no local accounts, and this deployment does not
  allow its unauthenticated `noop` mode.
- An address for Nebraska that two groups can reach:
  - the **production network** of your Flatcar hosts, for update checks and
    payload downloads;
  - operators' browsers, for the UI.

  For example `http://netboot.lan:8000`. This is `NEBRASKA_URL` below.
- Disk space: each mirrored version adds about 300–500 MB. With this layout
  the published payload is a hard link to netbootd's copy, so it takes no
  extra space.

## 2. Create the OIDC client

Nebraska 4.x logs users in from the browser using the authorization code
flow with PKCE. Create a **public** client (single-page application, no
client secret) with these settings:

| Setting | Value |
|---|---|
| Client type | public / SPA; authorization code flow only (no implicit grant) |
| Redirect URI | `<NEBRASKA_URL>/auth/callback` |
| Web origin (CORS) | `<NEBRASKA_URL>` |
| Post-logout redirect | `<NEBRASKA_URL>/` |
| Access token audience | an identifier for Nebraska's API, e.g. `nebraska-api` → `NEBRASKA_OIDC_AUDIENCE` |
| Roles claim | an array claim, by default named `roles`, that holds the user's roles |

Nebraska checks that the access token's `aud` claim contains
`NEBRASKA_OIDC_AUDIENCE`. If it does not, the login appears to work but every
API call returns 401.

**Keycloak:**
1. Create a client, e.g. `nebraska`, with client authentication **off**
   (public), standard flow only, and the redirect URI and web origin from the
   table.
2. Add realm roles such as `nebraska-admin` and `nebraska-viewer`, and assign
   them to users or groups.
3. In the client's dedicated scope, add two mappers:
   - an **Audience** mapper: *Included Custom Audience* `nebraska-api`,
     *Add to access token* on, *Add to ID token* off;
   - a **User Realm Role** mapper: *Token Claim Name* `roles`, multivalued,
     *Add to access token* on.

**Dex:** Dex issues access tokens whose audience is the client ID, so set
`NEBRASKA_OIDC_AUDIENCE` to the same value as `NEBRASKA_OIDC_CLIENT_ID`.

**Other providers:** see Nebraska's
[OIDC migration guide](https://github.com/flatcar/nebraska/blob/main/docs/oidc-migration-guide.md).
If your provider does not put roles in the access token, Nebraska can read
them from the UserInfo endpoint (`-oidc-use-userinfo`). Add that flag to the
`nebraska` service's `command` in a compose override of your own.

## 3. Configure the deployment

All of this happens in the repository's `deploy/` directory, next to
`docker-compose.prod.yml`.

**Settings:** copy `.env.example` to `.env` and fill in every value:

```sh
cp deploy/.env.example deploy/.env
```

| Variable | Example | Meaning |
|---|---|---|
| `NEBRASKA_IMAGE` | `ghcr.io/flatcar/nebraska:4.0.3` | A released 4.x image. Pin it by digest in production (`…@sha256:…`). |
| `NEBRASKA_URL` | `http://netboot.lan:8000` | The address hosts and browsers use. Nebraska puts it in the payload URLs it sends to hosts. |
| `NEBRASKA_LISTEN` | `8000` or `10.0.0.5:8000` | The published port, optionally bound to one address. |
| `NEBRASKA_OIDC_ISSUER_URL` | `https://sso.lan/realms/infra` | The provider's issuer. Nebraska must be able to reach it at startup. |
| `NEBRASKA_OIDC_CLIENT_ID` | `nebraska` | The public client from step 2. |
| `NEBRASKA_OIDC_AUDIENCE` | `nebraska-api` | The audience in the access tokens. |
| `NEBRASKA_OIDC_ADMIN_ROLES` | `nebraska-admin` | Comma-separated roles with full access. |
| `NEBRASKA_OIDC_VIEWER_ROLES` | `nebraska-viewer` | Comma-separated read-only roles. |
| `NEBRASKA_OIDC_ROLES_PATH` | *(empty)* | Where the roles array sits in the token; empty means `roles`. |

**Database password:** store it as a Docker secret. Keep it URL-safe,
because Nebraska takes it inside a connection URL.

```sh
install -d -m 0700 deploy/secrets
openssl rand -hex 32 > deploy/secrets/nebraska_db_password
chmod 0644 deploy/secrets/nebraska_db_password   # the containers must read it
```

Both `deploy/.env` and `deploy/secrets/` are ignored by git. Never commit
them.

**netbootd** (`deploy/netbootd.yaml`): point netbootd at Nebraska and give it
the shared package directory:

```yaml
boot_files:
  flatcar:
    auto_fetch: true
    channels: [stable]                 # the channels you install and update from
    update_server_url: http://netboot.lan:8000/v1/update/   # <NEBRASKA_URL>/v1/update/
    package_dir: /var/lib/netbootd/artifacts/nebraska       # exactly this path in Docker
    fetch_update_payloads: true        # the default
```

`package_dir` must be this path. It is the `nebraska` directory of
netbootd's `artifacts` volume, which is also the directory Nebraska mounts.

## 4. Start it

```sh
docker compose -f deploy/docker-compose.prod.yml \
  -f deploy/docker-compose.nebraska.yml up -d --build
```

Compose refuses to start if a setting is missing. These new services start:

| Service | Role |
|---|---|
| `nebraska-init` | One-shot. Creates `nebraska/` in the artifacts volume, owned by root with group `nobody` and mode 2775. netbootd writes there as the owner and Nebraska as the group: Nebraska refuses to start unless it can create files in its package directory. Shows as *exited (0)*. |
| `nebraska-db` | Postgres 16 for Nebraska. No published port, internal network only. |
| `nebraska` | The server on `NEBRASKA_LISTEN`. |

Compose does not notice edits to the mounted `netbootd.yaml`, so restart
netbootd to load the new settings:

```sh
docker compose -f deploy/docker-compose.prod.yml \
  -f deploy/docker-compose.nebraska.yml restart netbootd
```

Without the second `-f`, the prod deployment runs as before. Use both `-f` options for every later
`docker compose` command too: `ps`, `logs`, `pull`, `down`. Running with
only the prod file makes compose treat the Nebraska containers as orphans.

## 5. Check the installation

```sh
DC="docker compose -f deploy/docker-compose.prod.yml -f deploy/docker-compose.nebraska.yml"
$DC ps nebraska nebraska-db nebraska-init   # nebraska running, db healthy, init exited (0)
$DC logs --tail 50 nebraska
```

Check that an update check is answered. `noupdate` is the expected reply
until you register a package (step 7):

```sh
curl -s -X POST http://netboot.lan:8000/v1/update/ -H 'Content-Type: text/xml' --data \
 '<?xml version="1.0" encoding="UTF-8"?><request protocol="3.0" version="update_engine-0.4.10" updaterversion="update_engine-0.4.10" installsource="scheduler" ismachine="1"><os version="Chateau" platform="CoreOS" sp="4459.2.4_x86_64"></os><app appid="{e96281a6-d1af-4bde-9a0a-97b76e56dc57}" version="4459.2.4" track="stable" bootid="{test}" oem="qemu" machineid="netboot-test" alephversion="4459.2.4" lang="en-US" board="amd64-usr" hardware_class="" delta_okay="false"><updatecheck></updatecheck></app></request>'
# → ... <updatecheck status="noupdate"> ...
```

Then open `NEBRASKA_URL` in a browser and log in. Nebraska already contains
the **Flatcar Container Linux** application and its channels and groups.

## 6. Mirror a version and publish it

netbootd mirrors the update payload together with the install images:
- at startup, for the `channels` and `pinned` versions in its config;
- when you use **Boot Files → Fetch Flatcar**.

Progress shows up on the Boot Files page and in the events.

When `package_dir` is set, every verified payload is published there as
`flatcar-amd64-<v>.gz` and `flatcar-amd64-<v>.json`. Versions mirrored
*before* you configured Nebraska are published when netbootd starts. The
log says `published update payloads for nebraska` with a count.

On **Boot Files**, the **Flatcar updates** group lists each mirrored payload.
Expand a row to see the values Nebraska needs, each with a copy button, and a
**published** / **not published** chip. The same values come from
`GET /api/v1/artifacts/update-packages/<v>`, which needs the same login as
the web UI.

Check that Nebraska serves the file:

```sh
curl -sI http://netboot.lan:8000/flatcar/flatcar-amd64-4459.2.4.gz   # HTTP 200
```

## 7. Register the version in Nebraska

In the Nebraska UI, logged in with an admin role:

1. Open **Flatcar Container Linux** and add a package:
   - **Type:** Flatcar;
   - **URL:** `<NEBRASKA_URL>/flatcar/`;
   - **Filename, version, size, hash** (SHA-1, base64) and **SHA-256**
     (base64): copy them from the Boot Files row, or from the `.json` next to
     the payload. Copy the values exactly: hosts reject a payload whose size
     or hashes differ.
2. Point the **channel** your hosts follow, e.g. `stable`, at the new
   package.
3. Check the **group** for that channel. Hosts are matched to a group by the
   `GROUP` in their `update.conf`, which is the track name. The group's
   update policy must allow updates. Use its rollout limits to stage a fleet.

Nebraska registration is manual on purpose: netbootd mirrors and verifies,
and a person decides when a fleet moves to a new version.

## 8. Point Flatcar profiles at it

Edit each Flatcar profile, section **Updates & maintenance**:

| Field | Choose |
|---|---|
| Update source | **Default** uses the internal server once `update_server_url` is set. **Internal update server** says so explicitly. **Public** uses Flatcar's own servers and needs internet access. **Disabled** turns updates off. |
| Update group | Empty means the profile's channel, e.g. `stable`. Set it, e.g. to `canary`, to send these hosts to another Nebraska group with that track name. Create the group in Nebraska first. |
| Reboot strategy | **Reboot to apply** reboots inside the window. **Off** stages updates until a manual reboot. |
| Maintenance window start / Window length | e.g. `Sun 03:00` and `2h`, or `03:00` for a daily window. Set both or neither. The host's time zone is UTC unless the profile sets one. |

To stagger a fleet, give machines different **Maintenance window start
override** values in the machine dialog. An override keeps the profile's
window length.

The settings are rendered into the host at install time. **Existing hosts
keep the `update.conf` they were installed with**, so reinstall a host
through netbootd to apply changes. The profile preview shows the rendered
`update.conf` and warns about problems such as "update source is internal but
no update server is configured".

## 9. Check a host

After installing a host with the profile, its session timeline shows the
first-boot check `update_conf` passing. On the host:

```sh
cat /etc/flatcar/update.conf          # GROUP, SERVER=<NEBRASKA_URL>/v1/update/, REBOOT_STRATEGY, window
update_engine_client -status          # CURRENT_OP=UPDATE_STATUS_IDLE, NEW_VERSION=...
update_engine_client -check_for_update
journalctl -u update-engine -u locksmithd --since today
```

In Nebraska, the host appears under its group's instances after its first
update check. When a newer package is assigned to its channel, the host
downloads it, then reboots inside its window (`locksmithd` logs when it is
waiting for one).

## Rolling out a new version

1. Mirror it: automatic for `channels` in the config, or **Fetch Flatcar**.
2. Check that the Boot Files row says **published**.
3. Register the package in Nebraska (step 7) and point the channel at it.
   Use a separate group, such as `canary`, with its own profile update group,
   to try a version on a few hosts first.
4. Watch the group's instances in Nebraska and the hosts' reboots.

## Maintenance

- **Upgrade Nebraska:**
  1. Read its changelog: 4.x releases have changed OIDC requirements before.
  2. Change `NEBRASKA_IMAGE`.
  3. Pull and restart:

     ```sh
     $DC pull nebraska nebraska-init && $DC up -d nebraska
     ```

     Nebraska migrates its database at startup.
- **Back up** Nebraska's database (packages, channels, groups):

  ```sh
  $DC exec -T nebraska-db pg_dump -U nebraska nebraska > nebraska-$(date +%F).sql
  ```

  You don't need to back up the payloads: netbootd can mirror them again and
  republish them at startup.
- **Remove an old version:**
  1. Unassign it from every channel in Nebraska, then delete the package
     there.
  2. Delete the payload on netbootd's Boot Files page.
  3. Remove `flatcar-amd64-<v>.gz` and `.json` from the package directory.
     netbootd leaves published files in place, because Nebraska may still
     point at them:

     ```sh
     docker run --rm -v <project>_artifacts:/a alpine rm /a/nebraska/flatcar-amd64-<v>.gz /a/nebraska/flatcar-amd64-<v>.json
     ```

     The volume is `<project>_artifacts`; `docker volume ls` shows the name.
     If you skip this step, netbootd publishes the version again at its next
     start.
- **TLS:** Nebraska itself serves plain HTTP. For the UI, put a
  TLS-terminating reverse proxy in front of it and set `NEBRASKA_URL` (and
  netbootd's `update_server_url`) to the `https://` address. Hosts must then
  trust the proxy's certificate. Payloads are signature-checked by
  `update_engine` either way.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `nebraska` keeps restarting; log: `error setting up oidc provider` | Nebraska cannot fetch `<issuer>/.well-known/openid-configuration` at startup. Check `NEBRASKA_OIDC_ISSUER_URL`, and DNS and the route from the Docker host to the provider. |
| log: `invalid OIDC configuration` | A client ID, issuer, admin roles or viewer roles setting is empty. |
| log: `invalid Flatcar packages path` | Nebraska cannot create files in `/packages`. Check that `nebraska-init` exited 0 (`$DC logs nebraska-init`). |
| Login works, then every page fails with 401 | The access token's `aud` does not contain `NEBRASKA_OIDC_AUDIENCE`. Add the audience mapper (step 2). |
| Logged in but no admin actions | The token's roles, at `NEBRASKA_OIDC_ROLES_PATH`, do not include an admin role. Decode the access token and check the claim. |
| Boot Files row says **not published** | `package_dir` is not `/var/lib/netbootd/artifacts/nebraska`, or the files were removed. Fix the config and `restart netbootd`; it publishes what is missing at startup. |
| Profile save fails: "internal update server is not configured" | `update_server_url` is empty in `netbootd.yaml`. |
| Host's first-boot check `update_conf` fails | The host's `update.conf` differs from what was rendered. See the check's detail in the session timeline. |
| Host never updates; Nebraska shows no instance | The host cannot reach `NEBRASKA_URL` from the production network, or the host's `SERVER` is not Nebraska. Run `update_engine_client -check_for_update` and read `journalctl -u update-engine`. |
| Host checks in but stays on its version | The channel does not point at a newer package, the group's policy blocks updates, or the host's `GROUP` matches no group track. |
| Host downloads but fails the payload | The package's size or hashes in Nebraska differ from the file. Copy them again from Boot Files. |
| Update installed, no reboot | `REBOOT_STRATEGY=off`, or the host is waiting for its window. `journalctl -u locksmithd` says which. |

## Reference

- Compose layer: [`deploy/docker-compose.nebraska.yml`](../deploy/docker-compose.nebraska.yml); settings template: [`deploy/.env.example`](../deploy/.env.example).
- Standalone recipe and hardening notes: [`deploy/nebraska/README.md`](../deploy/nebraska/README.md).
- Lifecycle settings (windows, data disk, Compose): [`docs/operations.md`](operations.md).
- Spec, design and validation: [`specs/003-flatcar-lifecycle/`](../specs/003-flatcar-lifecycle/).
- `make -C backend lint` runs `check-recipe.sh` over both compose files. It checks that auth is on, that secrets are not inline, and that the database is not exposed.
