# Upgrading VibeWarden

This guide explains how VibeWarden is versioned, how to upgrade, what the breaking
change policy is, and how to handle config migrations.

---

## How versioning works

VibeWarden follows [Semantic Versioning](https://semver.org/) (`MAJOR.MINOR.PATCH`):

| Component | Incremented when… |
|-----------|-------------------|
| `MAJOR`   | A breaking change is introduced (config key removed, API incompatibility, behavior change requiring action) |
| `MINOR`   | A new feature is added in a backward-compatible way |
| `PATCH`   | A bug fix or security patch is released, no behavior change |

**Pre-1.0 note:** While VibeWarden is `0.x`, minor version bumps (`0.1 → 0.2`) may
contain breaking changes. Each such release documents all breaking changes in the
[GitHub release notes](https://github.com/vibewarden/vibewarden/releases). Once 1.0.0
is tagged, the policy above is strictly enforced.

---

## Checking your current version

```bash
./vibew version
```

Example output:

```
vibew v0.19.0
```

`./vibew --version` produces identical output.

---

## How to upgrade

Upgrade the same way you installed. The three install paths are independent:
mixing them leaves you with two binaries and no clear winner on `PATH`.

| Installed with | Upgrade with |
|----------------|--------------|
| `npm install -g @vibewarden/cli` | `npm install -g @vibewarden/cli@latest` |
| `install.sh` or a direct download | `vibew upgrade` |
| Docker image | change the image tag, `docker compose pull` |

### Upgrading an npm-managed install

```bash
npm install -g @vibewarden/cli@latest   # or @X.Y.Z to pin
```

!!! warning "Do not run `vibew upgrade` on an npm install"
    `vibew upgrade` resolves the running binary to the copy inside the npm
    package's `vendor/` directory and replaces it there. The upgrade appears to
    succeed, but the binary no longer matches the installed package version, and
    the next `npm install -g` silently reverts it. Always upgrade npm installs
    with npm.

### Upgrading with `vibew upgrade`

`vibew upgrade` downloads and installs a new VibeWarden release, replacing the
running binary in-place.

```bash
vibew upgrade            # install the latest release
vibew upgrade v0.4.0     # install a specific version
vibew upgrade --dry-run  # preview without writing files
```

The command:

1. Resolves the target version (latest from the GitHub API, or the tag you
   supplied).
2. Downloads the binary archive for the current OS and architecture.
3. Verifies the SHA-256 checksum.
4. Replaces the running binary in-place (resolved via `os.Executable` +
   symlink evaluation). Falls back to `~/.vibewarden/bin` if resolution fails.
5. Touches `vibew`, `vibew.ps1`, `vibew.cmd` in the current directory when present.

If the target directory is not writable (e.g. `/usr/local/bin` without sudo),
the command automatically retries with `sudo`.

#### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--dry-run` | `false` | Print what would happen without writing any files |
| `--install-dir` | path of running binary | Directory to install the binary into |

### Upgrading to the latest release (alternative)

```bash
./vibew self-update
```

This fetches the latest stable release from
[github.com/vibewarden/vibewarden/releases](https://github.com/vibewarden/vibewarden/releases)
and re-downloads the binary on the next `vibew` invocation.

!!! warning "Review the release notes first"
    Always read the release notes before upgrading across a MAJOR version boundary.
    Run `./vibew version` and compare it against the target version before proceeding.

### Upgrading the Docker image

If you run VibeWarden via the Docker image directly, update the image tag in your
`docker-compose.yml` (or generated file):

```yaml
services:
  vibewarden:
    image: ghcr.io/vibewarden/vibewarden:v0.13.0   # change this line
```

Then pull and restart:

```bash
docker compose pull vibewarden
docker compose up -d vibewarden
```

---

## Breaking change policy

### What counts as a breaking change

VibeWarden considers the following to be breaking changes that require a MAJOR version
bump (after 1.0.0):

- Removing or renaming a config key in `vibewarden.yaml` without a deprecation period
- Changing the default value of an existing config key in a way that alters observed behavior
- Removing a CLI flag or sub-command
- Removing or renaming a field in the structured log schema (`event_type`, `payload` shape)
- Removing a Prometheus metric name or label that was present in a prior stable release

### What is not a breaking change

- Adding a new config key with a sensible default
- Adding a new CLI flag or sub-command
- Adding a new Prometheus metric
- Adding a new field to a structured log event's `payload`
- Improving error messages or log output
- Internal refactoring with no observable behavior change

### Deprecation process

When a config key, CLI flag, or schema field is scheduled for removal, it goes through
a **two-release deprecation cycle**:

1. **Deprecation release** — the old name still works; a deprecation warning is printed
   at startup. The new name is documented in the release notes and in this guide.
2. **Removal release** — the old name is removed in the next MAJOR release. The
   release notes contain migration instructions.

---

## Config migration

### `OPENBAO_DEV_ROOT_TOKEN` → `OPENBAO_ROOT_TOKEN` (v0.19, removed in v0.20)

The credential key written to `.credentials` was renamed from `OPENBAO_DEV_ROOT_TOKEN`
to `OPENBAO_ROOT_TOKEN`. The misleading `DEV_` prefix implied the token was only for
dev use — it was always the credential used in prod contexts too.

The old name is still recognised by `vibew bundle` until v0.20. `vibew bundle` prints
a deprecation warning when `OPENBAO_DEV_ROOT_TOKEN=` is detected in `.credentials` and
continues to work until v0.20.

**Migration steps:**

1. Open `.credentials` in your project directory.
2. Rename the `OPENBAO_DEV_ROOT_TOKEN=` line to `OPENBAO_ROOT_TOKEN=`.
3. Re-run `vibew bundle` to regenerate the bundle with the new key name.

**Warning — production deployments:** In v0.19+, `seed-secrets.sh` writes
`OPENBAO_UNSEAL_KEY` into `.credentials` on first boot. This key is required to
unseal the vault after every host reboot. Back up `.credentials` before editing or
re-generating it. Do not overwrite the host `.credentials` by copying a freshly
generated bundle `.credentials` — the new file will not contain the `OPENBAO_UNSEAL_KEY`
written at boot time.

If `OPENBAO_UNSEAL_KEY` is lost, see the [OpenBao: unseal key missing](troubleshooting.md#openbao-unseal-key-missing-after-host-reboot-or-bundle-re-run)
troubleshooting entry for the recovery procedure.

---

### Generated `kratos.yml` auth UI URLs: `/auth/*` → `/_vibewarden/*`

Up to and including v0.21.0, `vibew generate` / `vibew bundle` wrote every
`selfservice.flows.*.ui_url` in `kratos/kratos.yml` as `/auth/login`,
`/auth/registration`, `/auth/recovery`, `/auth/settings`, `/auth/verification`
and `/auth/error`. The built-in auth UI has never served those paths — it serves
`/_vibewarden/login`, `/_vibewarden/registration`, `/_vibewarden/recovery`,
`/_vibewarden/verification` and `/_vibewarden/settings`.

**Symptom:** anything Kratos redirects on its own (an expired login flow, the
logout return URL, the error page) lands on a path VibeWarden does not route, so
the request falls through to your app and you get your app's 404 instead of a
login page. Clicking a link to `/_vibewarden/login` yourself still works, which
is why this can hide for a while.

**Migration:** regenerate. No `vibewarden.yaml` change is needed.

```bash
vibew generate     # or: vibew bundle
docker compose up -d --force-recreate kratos
```

If you pinned a hand-written Kratos config with `overrides.kratos_config`,
VibeWarden copies that file verbatim and cannot fix it for you — update the
`ui_url` values in your own file to the `/_vibewarden/*` paths above.

**If you serve your own auth pages,** set `auth.ui.mode: custom` and the
`auth.ui.*_url` keys. The generated `kratos.yml` then points the flows at your
URLs instead. Absolute URLs are used as-is; a path such as `/login` is resolved
against your public base URL. Flows with no key of their own
(`verification`, `error`) fall back to `auth.ui.login_url`.

```yaml
auth:
  ui:
    mode: custom
    login_url: https://myapp.example.com/login
    registration_url: https://myapp.example.com/register
    settings_url: https://myapp.example.com/settings
    recovery_url: https://myapp.example.com/recovery
```

---

### `auth.ui` branding now applies to the built-in auth pages

Up to and including v0.21.0, the `auth.ui` block was parsed and validated but
never reached the auth plugin, so none of it applied. Fixing that
([#1511](https://github.com/vibewarden/vibewarden/issues/1511)) changes two
things on any existing project with `auth.mode: kratos`.

**1. `auth.ui.mode: custom` stops serving the built-in pages.** Until now,
custom mode still got the sidecar's own
`/_vibewarden/{login,registration,recovery,verification,settings}` pages and
routes. The built-in UI is no longer started in custom mode at all, and
unauthenticated requests redirect to your `auth.ui.login_url`.

**Before you regenerate or redeploy, confirm that `login_url` actually
serves a login page.** It may have been dead the whole time without you
noticing, because the built-in pages were covering for it. An absolute URL is
used as-is; a bare path such as `/login` is resolved against your public base
URL and must be reachable without a session (add it to `auth.public_paths` if
your app gates it).

```bash
curl -I https://<your-domain>/login   # expect 200, not 404 or a redirect loop
```

If it is not ready, switch back to `auth.ui.mode: built-in` (the default),
regenerate, and move to custom mode later.

**2. Your colours apply, and the default background changes.** A project that
set `primary_color` / `background_color` gets those colours for the first time.
A project that set neither moves from the old adapter fallback `#F3F4F6` to the
documented `auth.ui.background_color` default `#1a1a2e`, so the built-in login
page goes from light grey to dark. To keep the previous look:

```yaml
auth:
  ui:
    background_color: "#F3F4F6"
```

**Also:** `auth.ui.logo_url` is now validated as a browser asset URL, and
validation runs on the startup path. A malformed value that was previously
inert (`logo.png`, `javascript:...`, `//host/logo.png`) now fails config
validation and the sidecar refuses to start. Use an absolute `http(s)` URL or a
root-relative path (`/static/logo.png`). Run `vibew validate` before upgrading
to catch this without downtime.

---

### `vibew add auth` / `vibew wrap --auth`: Kratos URLs now point at the `kratos` service

Up to and including v0.21.0, `vibew add auth` and `vibew wrap --auth` wrote
`kratos.public_url` / `kratos.admin_url` as `http://localhost:4433` /
`http://localhost:4434` and also wrote an absolute `auth.login_url`. Both are
wrong from inside the sidecar's own container, where `localhost` is the sidecar
itself, not the `kratos` service.

**Symptom:** the admin API returns `503 service_unavailable`
(`dial tcp [::1]:4434: connect: connection refused`), `/self-service/login/browser`
returns `502`, and unauthenticated requests redirect off the sidecar to
`http://localhost:4433/...`, a port the generated stack never publishes.

**v0.22.0 fixes the generators**: both commands now write
`http://kratos:4433` / `http://kratos:4434` and omit `auth.login_url` entirely.

**Existing projects are not migrated automatically.** A `vibewarden.yaml`
already generated by either command keeps the broken values. Fix it by hand:

```yaml
kratos:
  public_url: http://kratos:4433
  admin_url: http://kratos:4434
auth:
  # delete login_url entirely — the middleware's sidecar-relative
  # /self-service/login/browser default takes over once it's gone
```

or delete the `kratos:` block and the `auth.login_url` key and re-run
`vibew add auth` / `vibew wrap --auth` to regenerate them.

If you run the binary outside Docker (not via the generated compose stack),
the `127.0.0.1` defaults still apply — set the URLs to whatever host and port
resolve for your setup instead of `kratos`.

---

### `security_headers` now applies to VibeWarden's own routes, not just the app

Up to and including v0.21.0, a configured `security_headers` block only reached
the app-proxied route. The built-in login page (`/_vibewarden/login`), the
admin API (`/_vibewarden/admin/*`), and the Kratos proxy (`/self-service/*`,
`/_vibewarden/config`) answered with no security headers at all — no
`X-Frame-Options`, no CSP, no `nosniff`.

**v0.22.0 applies the same header set to every response the sidecar serves.**
No config change is required — this takes effect on upgrade, without a
`vibew generate` / `vibew bundle` regeneration step.

**Check before upgrading if you rely on the old gap:**

- If anything embeds the built-in login page in an `<iframe>` from another
  origin, `X-Frame-Options` / `frame-ancestors` now blocks it.
- `response_headers` overrides are still applied to the app-proxied route
  only. They never applied to VibeWarden's own routes and still do not — if
  you were using an operator override to loosen a header on the admin API or
  login page specifically, that override was never effective and remains so.

---

### Generated credentials are reused across runs; `vibew down -v` deletes them (v0.24.0)

Up to v0.23.0, every `vibew dev`, `vibew generate` and `vibew obs up` wrote fresh
random credentials to `.vibewarden/generated/.credentials` (ADR-009 requirement 2).
The `kratos-db` volume survives across runs and Postgres only honours
`POSTGRES_PASSWORD` when it initialises an *empty* volume, so the second run in any
project left `kratos-migrate` unable to authenticate and `vibew dev` stalled for
minutes. Since v0.24.0 credentials are generated **once per project** and reused;
only missing or empty values are filled in (ADR-115).

!!! warning "One `vibew down -v --yes` is required if your project is already stuck"
    Projects whose `kratos-db` volume holds a password from a pre-v0.24.0 run are
    **not** auto-repaired: the now-reused `.credentials` is still the wrong password
    for that volume. Run this once after upgrading (it destroys local auth data —
    users and sessions):

    ```bash
    vibew down -v --yes
    vibew dev
    ```

    From then on repeated `vibew dev` keeps your local users and sessions.

Two other changes come with it, neither requiring a config change:

- **`vibew generate --rotate-credentials`** forces fresh values on demand and warns
  that `vibew down -v --yes` is then required before the next start. On `vibew dev`
  the rotation and the volume removal have to happen in one run, so the working form
  is `vibew dev --rebuild --volumes --rotate-credentials`; a bare `vibew dev
  --rotate-credentials` is refused on a vibew-managed Kratos stack and names that
  command.
- **`vibew down -v` (and `vibew dev --rebuild --volumes`) now also delete
  `.vibewarden/generated/.credentials` and `.vibewarden/generated/.env`**, so the
  credentials and the volume they unlock are destroyed together. `vibew secret get`
  finds nothing until the next `vibew dev` or `vibew generate`. Nothing is deleted
  in a directory with no generated compose file.

`vibew bundle` inherits the same reuse: re-bundling into an output directory that
already holds a `.credentials` keeps those values, so a host that preserved its
Postgres volume across deploys keeps authenticating. The flip side is that two bundles
from one output directory ship the same secrets — use `vibew bundle --overwrite`
(which replaces the `.env` **and** rotates the credentials behind it) or a fresh
`--output` directory when a second host needs its own set. If a host's volume was
initialised with credentials you have since rotated, remove the volume on that host or
copy its existing `POSTGRES_PASSWORD` into the bundle before deploying.

---

### Invalid `Host` rejected with 400; compression ignores request `no-transform` (v0.24.0)

v0.24.0 moves the embedded Caddy to 2.11.9, which changes two request-handling
behaviours. No config change is required for either.

- **Requests with an invalid or dots-only `Host` header now get `400 Bad Request`**
  before any route runs. If a script or health check sends a malformed `Host`,
  update it to send a valid one.
- **Response compression (`compression.enabled`, default `true`) no longer honours
  a request's `Cache-Control: no-transform`.** A client that accepts a compressed
  encoding gets a compressed body even if it asked not to have the response
  transformed. A `no-transform` on the upstream's *response* is still honoured.
  Compressed responses and those it declines to compress now always carry
  `Vary: Accept-Encoding`, so a cache or CDN in front of VibeWarden may now store
  separate entries per `Accept-Encoding`.

---

### WebSocket upgrades: no 30-second cut-off, `401` instead of `302` (v0.25.0)

Three behaviour changes on the WebSocket upgrade path. No config change is
required; one of them may let you remove a workaround.

- **`resilience.timeout` (default `30s`) is no longer applied to an upgrade
  request.** Until now it was, so on a default install every WebSocket
  connection was closed after 30 seconds. If you worked around that with
  `resilience.timeout: "0"`, put the default back — leaving it off also removes
  the `504` on a genuinely hung upstream for ordinary requests.
- **`resilience.retry` is no longer applied to an upgrade request.** With retry
  enabled an upgrade used to receive a `101` with no tunnel behind it and the
  client hung forever. Retry still never applies to a handshake (it cannot be
  replayed), but the connection now works instead of hanging.
- **In Kratos mode an unauthenticated upgrade gets a plain `401`, not a `302` to
  `auth.login_url`.** Ordinary requests still redirect. If any client read the
  `Location` header of that redirect it will no longer find one; a browser
  `WebSocket` never exposed it in the first place. Handle `401` on the
  connection-failure path and send the user to the login page yourself.

See [WebSockets and streaming](websockets.md) and ADR-118.

---

### The sidecar image runs as uid 10001, not root (v0.25.0)

`ghcr.io/vibewarden/vibewarden` used to run its entrypoint as root. It now runs
as uid/gid `10001:10001` (account `vibewarden`). Verify with:

```bash
docker inspect ghcr.io/vibewarden/vibewarden:latest --format '{{.Config.User}}'
# 10001:10001
```

Nothing in your `vibewarden.yaml` changes, and the certificate path inside the
container is deliberately unchanged (`/root/.local/share/caddy`, now owned by
uid 10001), so existing volume mounts keep working.

**What does need attention is the ownership of an existing certificate volume.**
Docker does not re-apply the image directory's ownership to a volume that already
has content, so a `vibewarden-data` volume created by v0.24.x or earlier stays
root-owned and the non-root sidecar cannot read the certificates it issued
itself.

- **Generated stacks**: just regenerate. `vibew bundle` / `vibew generate` now
  emit a one-shot `vibewarden-init` service that chowns the volume before the
  sidecar starts, and the sidecar waits on it with
  `condition: service_completed_successfully`. It is a no-op on fresh volumes.
  An exited `vibewarden-init` in `docker compose ps` is expected, like
  `kratos-migrate`.
- **Hand-written compose files, Helm, or `vibew eject` output**: run the chown
  once, with the stack stopped.

```bash
docker compose down
docker run --rm -v <project>_vibewarden-data:/data alpine chown -R 10001:10001 /data
docker compose up -d
```

Use `docker volume ls` to confirm the volume name — Compose prefixes it with the
project name.

If you skip this, the sidecar refuses to start and prints that exact command.
It fails **before** any ACME issuance, so a forgotten chown costs you a restart,
not a Let's Encrypt rate-limit slot.

Two more things must be readable by uid 10001:

- **`vibewarden.yaml`**. `vibew init` writes it `0644`, and `vibew add` now
  preserves that mode (it used to rewrite the file as `0600`, which made the
  bind-mounted config unreadable to the container on a Linux host). If a
  pre-upgrade `vibew add` left your config at `0600`, run
  `chmod 644 vibewarden.yaml` — it holds `${ENV}` references, not plaintext
  secrets. The same applies inside a deploy bundle, where `vibew bundle` used to
  write the mounted `vibewarden.yaml`, `.sidecar/global.yaml` and
  `sites/<project>/` tree owner-only; re-running `vibew bundle` repairs the
  modes in place, so no manual `chmod` is needed on the bundle.
- **`tls.cert_path` / `tls.key_path`** under `tls.provider: external`. Run
  `chown 10001 <key>` on the host and recreate the container.

Other consequences:

- `cap_add: [NET_BIND_SERVICE]` is **not** needed to bind :80/:443, now or
  before. Docker sets `net.ipv4.ip_unprivileged_port_start=0` per container
  network namespace. `docs/production-hardening.md` used to claim otherwise;
  that was wrong. Rootless Podman does not set the sysctl and is not a supported
  target.
- Any tooling that `docker exec`s into the sidecar and writes files, or that
  assumes cert files are owned by uid 0, needs updating.
- The sidecar no longer writes Caddy's `autosave.json`. Nothing read it back,
  and it contained the admin token in plaintext.
- `make demo`, `make demo-tls` and the `docker run … generate` snippets in
  `examples/demo-app/README.md` now pass `--user "$(id -u):$(id -g)"`, so
  generated files stay owned by you. If you scripted that invocation yourself,
  add the same flag.

---

### Rate-limit store container is now Valkey (v0.25.0)

Only affects projects with `rate_limit.store: redis` and no
`rate_limit.redis.url` — that is, the ones whose generated stack runs a local
store container. Regenerate to pick it up.

The generated compose file now pins `valkey/valkey:9-alpine` instead of
`redis:7-alpine`. Valkey is the Linux Foundation fork of Redis 7.2.4 under
BSD-3-Clause, is RESP-compatible, and is a third of the size of `redis:8-alpine`;
Redis 7.4 and later are RSALv2 / SSPLv1, with AGPLv3 added in Redis 8, none of
which is on VibeWarden's approved license list.

Nothing in your config changes. The service name, the `redis` compose profile
and every `rate_limit.redis.*` key keep the `redis` name, so
`rate_limit.redis.address: redis:6379` still resolves. The container's own
`command` and healthcheck move to `valkey-server` and `valkey-cli` (the image
symlinks the `redis-*` names too).

**The data volume is renamed from `redis-data` to `valkey-data`, and that rename
is load-bearing.** Valkey 9 cannot read the RDB base file that `redis:7-alpine`
writes under `--appendonly yes`:

```
# Can't handle RDB format version 12
# Error reading the RDB base file appendonly.aof.2.base.rdb, AOF loading aborted
```

On the old volume the container would exit 1, crash-loop under
`restart: unless-stopped`, never report healthy, and take the whole stack down
with it through the sidecar's `depends_on: redis: {condition: service_healthy}`.
Starting on a fresh `valkey-data` volume avoids that entirely, and costs nothing:
the store holds token buckets with a TTL of at most a few minutes, so there is
nothing worth carrying over.

Your old `redis-data` volume is left behind, unused. Delete it once the stack is
up:

```bash
docker volume rm <project>_redis-data
```

If you edited the `redis` service by hand, re-apply your changes on top of the
regenerated file. If you kept a hand-edited compose file that still mounts
`redis-data`, remove the volume before starting the new image:

```bash
docker compose rm -sf redis
docker volume rm <project>_redis-data
```

Pointing `rate_limit.redis.url` at your own Redis, Upstash, ElastiCache or
Redis Cloud instance is unaffected — the client is unchanged `go-redis` speaking
RESP, and no local container is generated in that case.

---

### PostgreSQL 17 → 19 (v0.26.0)

Only affects projects whose generated stack runs its own database — `auth.mode:
kratos`, Kratos managed locally, and no `database.external_url`. If you point
VibeWarden at your own or a managed Postgres, nothing here applies.

The generated stack moves from `postgres:17-alpine` to `postgres:19-alpine`, and
the data volume moves with it. **Your existing data is not readable by the new
image in place**, for two independent reasons: every Postgres major changes the
catalog version, and from version 18 the official image puts the cluster in
`/var/lib/postgresql/<major>/docker` with the `VOLUME` one level up
([docker-library/postgres#1259](https://github.com/docker-library/postgres/pull/1259)),
so the old `kratos-db-data` volume is not even in the right place any more.

So the regenerated stack carries its own upgrade path: one command, run once,
with the stack down. Your old volume is never written to.

```bash
vibew generate                 # or `vibew bundle`, then deploy the bundle
docker compose up -d           # kratos-db-import stops here and tells you this
docker compose down
docker compose --profile pg-upgrade run --rm kratos-db-export
docker compose up -d
```

What each step does:

- `docker compose up -d` brings up an empty Postgres 19 cluster on the new
  `kratos-db-store` volume. The one-shot `kratos-db-import` service sees that
  your data is still on 17, **exits 1 and prints the command above**. Kratos and
  `kratos-migrate` wait on it, so nothing is written anywhere and no schema is
  created on the empty cluster. This is deliberate: a stack that silently came up
  with an empty user database would look fine and have no users.
- `kratos-db-export` runs Postgres **17** (the only image that can read your data
  directory), starts a socket-only cluster off the old volume, `pg_dump`s the
  `kratos` database plus a per-table row-count manifest into the `kratos-db-dump`
  volume, and stops the cluster cleanly. This is the one step that pulls an extra
  image, and only stacks that are upgrading ever pull it.
- The second `docker compose up -d` restores the dump into the new cluster in a
  single transaction, re-counts every table against the manifest, and marks the
  migration done. `kratos-migrate` then runs and finds nothing to apply, and your
  existing identities log in with their existing passwords.

    Before it touches anything, `kratos-db-import` waits for the new server to
    accept connections — up to **120 seconds**, after which it exits 1 having
    written nothing. On a slow host (a cold `initdb`, a loaded machine) raise the
    bound with `VIBEWARDEN_PG_WAIT_SECONDS`, set in the environment of the
    `docker compose up` that runs the import:

    ```bash
    VIBEWARDEN_PG_WAIT_SECONDS=300 docker compose up -d
    ```

    Accepted values are whole seconds from `0` to `999999`, written without
    leading zeros (`300`, not `0300`). Anything else is refused before the
    restore starts, with nothing written.

    If it does time out, nothing is lost: your pre-upgrade data is still in
    `kratos-db-data`, the export is still in `kratos-db-dump`, and bringing the
    stack up again retries the restore. Check `docker compose logs kratos-db`
    first — a server that never accepts connections at all is a different
    problem, and a longer wait will not fix it.

Check it went through:

```bash
docker compose logs kratos-db-import   # "restore complete", "row counts match"
```

**Three volumes exist afterwards.** `kratos-db-store` holds the live cluster.
`kratos-db-dump` holds the dump and the markers. `kratos-db-data` is **kept, not
deleted**: it is still a bootable Postgres 17 cluster and is your only
pre-upgrade copy. Leave it until you have confirmed a user can log in, then
remove the two you no longer need:

```bash
docker volume rm <project>_kratos-db-dump <project>_kratos-db-data
```

On a fresh stack, `kratos-db-data` and `kratos-db-dump` are created empty and can
be removed right away.

!!! danger "`docker compose down -v` deletes your only pre-upgrade copy"
    As with the TLS certificates, `down -v` (and `vibew down -v`) removes every
    volume in the project, including `kratos-db-data`. Do not run it on a stack
    you have just upgraded until you are satisfied with the new cluster.

**Rolling back.** The old volume is untouched, so a rollback is "put the old tag
and the old mount back": reinstall the previous VibeWarden release, regenerate,
and the compose file pins `postgres:17-alpine` with
`kratos-db-data:/var/lib/postgresql/data` again. Anything written *after* the
upgrade stays in `kratos-db-store` and is not carried back.

!!! warning "If you roll back, use the stack, and then upgrade again"
    The markers in `kratos-db-dump` make both one-shot services no-ops, so the
    second upgrade would restore the *original* dump and silently drop whatever
    the rollback-era stack wrote. Remove `<project>_kratos-db-dump` and
    `<project>_kratos-db-store` before upgrading a second time.

**Skipping a major.** `kratos-db-export` ships exactly one old major — the one
the previous release pinned. If your data is on anything else it refuses to run
and says which major it found, rather than reading a data directory its binaries
do not understand. Your old volume stays bootable by its own major, so the way
out is to step through releases one at a time. Upgrade through this release
rather than past it.

Other things the upgrade refuses to do, each with the reason printed:

| Refusal | Why |
|---|---|
| `postmaster.pid` is present in the old volume | Another container may still be running on that data directory, and two postmasters on one directory corrupt it. Run `docker compose down` first. If the old stack crashed and you are sure nothing holds the volume, re-run the export with the override passed into the container: `docker compose --profile pg-upgrade run --rm -e VIBEWARDEN_PG_FORCE_EXPORT=1 kratos-db-export`. |
| Databases other than `kratos` exist on the old cluster | You created them by hand; the upgrade moves only the database VibeWarden owns. Dump them yourself first. |
| `standard_conforming_strings` is off | PostgreSQL 19 refuses to load a pre-19 dump taken with it off, so the export stops before producing one you could not restore. |
| The new database already holds tables | Restoring over live data is the only irreversible step in this flow, so it is refused rather than guessed at. |
| The new server did not accept connections in time | `kratos-db-import` waits `VIBEWARDEN_PG_WAIT_SECONDS` (default 120) for the new cluster and then exits 1 without writing anything, rather than failing mid-restore. Read `docker compose logs kratos-db` for the real cause; if the host is simply slow, `VIBEWARDEN_PG_WAIT_SECONDS=300 docker compose up -d` raises the bound (the generated compose file passes the variable through to the import container). |
| `VIBEWARDEN_PG_WAIT_SECONDS` is not a plain whole number | The wait must be whole seconds from `0` to `999999` with no leading zeros (`300`, not `0300`): the container shell reads a leading zero as octal, so `010` would mean 10 seconds to you and 8 to the script. Checked before the restore starts, so nothing is written. |

The dev stack in the VibeWarden repo itself (`docker-compose.yml` at the repo
root) carries none of this: its data is disposable. If a pre-existing
`postgres_data` volume makes the container exit with "database files are
incompatible", clear it with `docker compose down -v`.

---

### OpenBao storage backend: `file` → `pebbledb` (v0.26.0)

Only affects projects with `secrets.store: openbao` **and** `profile: prod` —
that is, the ones whose generated stack runs OpenBao in server mode with a
persistent volume. Dev-profile stacks run OpenBao in in-memory dev mode and are
unaffected beyond the image tag.

The generated stack moves from `quay.io/openbao/openbao:2.5.5` to `2.7.4`.
**OpenBao 2.7.0 removed the `file` storage backend that the prod profile
declared**; a 2.7.x server started against the old `openbao/config.hcl` exits
with `unknown storage type file`. The generated config now declares
`storage "pebbledb"`, the non-HA durable backend upstream shipped in the same
change.

Regenerate (`vibew generate`, or `vibew bundle` for a deployed stack) and
restart. Your secrets are migrated for you: the regenerated stack adds a
one-shot `openbao-init` service that runs `bao operator migrate` exactly once,
copying every key from the old volume into the new one, and `openbao` is held
behind `condition: service_completed_successfully` so the server never starts on
a half-migrated store. The copy happens below the encryption barrier, so **your
existing unseal key and root token stay valid** — nothing in `.credentials`
changes.

```bash
vibew generate
docker compose up -d
docker compose logs openbao-init   # "All of the keys have been migrated."
```

Two volumes are involved afterwards. `openbao-store` holds the live pebbledb
database. The old `openbao-data` volume is **kept, not deleted**: after the
migration it is your only copy of the pre-migration data, so it is the rollback
path. Leave it in place until you have confirmed `vibew secret get` works, then
remove it if you want the space back:

```bash
docker volume rm <project>_openbao-data
```

On a fresh stack `openbao-data` is created empty and can be removed right away.

!!! warning "Do not skip this release on the way to OpenBao 2.8.x"
    `file` survives in 2.7.x only as a `bao operator migrate` *source*, and that
    goes too in 2.8.0. A stack that stays on 2.5.5 until the generated pin
    reaches 2.8.x cannot migrate its data at all, and no VibeWarden release can
    recover it. Upgrade through this release.

If `openbao-init` exits with `found both legacy file-backend data … and an
initialized pebbledb store`, it has refused to overwrite a live store with
stale keys — that happens if a pebbledb store was initialized before the
migration ran. Decide which copy is the real one: to keep the new store,
`docker run --rm -v <project>_openbao-store:/d alpine touch
/d/.vibewarden-storage-migrated`; to discard it and migrate the old data,
`docker volume rm <project>_openbao-store` and start again.

One more change in the same release: the generated `seed-secrets` service now
pins `user: "0:0"`. From OpenBao 2.6.0 the image's default user is uid 100, and
that service overrides the entrypoint with `sh`, so it never reaches the
entrypoint's own `su-exec openbao` line — as uid 100 it could not write the
generated root token and unseal key back into the owner-only `.credentials`
file. It is a one-shot init container on localhost; the long-running `openbao`
server runs as uid 100 either way, as it always has.

---

### `sslmode=verify-ca` without a CA bundle now checks the host name (v0.26.1)

Only affects a `database.url` that carries `sslmode=verify-ca` with no CA bundle
configured (`sslrootcert`, `PGSSLROOTCERT` or `~/.postgresql/root.crt`). The
audit log connection used to accept any publicly trusted certificate there,
whatever host it was issued for (GHSA-w722-7wvf-5whx in pgx). It now also
requires the certificate to match the host, as `verify-full` does. If the
connection fails after upgrading, set `PGSSLROOTCERT` to your database's CA
bundle, or connect by the name on the certificate.

---

### Observability stack: Grafana 13.4.1 (v0.26.1)

The generated compose file now pins `grafana/grafana:13.4.1`, which carries eight
CVE fixes. This only affects projects running the `observability` profile.
Regenerate to pick it up.

---

### Observability stack: OTel Collector 0.167 (v0.25.0)

The generated compose file now pins
`otel/opentelemetry-collector-contrib:0.167.0` (was 0.123.0). This only affects
projects running the `observability` profile. Regenerate to pick it up — the
generated collector config changes with the image and the two must move
together.

Two components the old config used are gone or going upstream, so the generated
`observability/otel-collector/config.yaml` changes:

- The contrib `loki` exporter was removed in 0.131.0. Logs now go to Loki's own
  OTLP endpoint (`http://loki:3100/otlp`) through the core `otlp_http` exporter.
- The `batch` processor was deprecated in 0.167.0 and is replaced by
  `queue_batch`, with the same 10s flush and 1024-item batch size.

The generated `observability/loki/loki-config.yml` gains an explicit
`allow_structured_metadata: true`; Loki rejects OTLP log pushes without it.

Loki labels the collector's log streams from OTLP resource attributes, so they
now carry `service_name="vibewarden"` where the old exporter wrote
`job="vibewarden"`. The dashboard's log panels read the Promtail streams
(`{service="vibewarden"}`) and are unaffected. If you wrote your own LogQL
against `job="vibewarden"`, switch it to `service_name="vibewarden"`.

If you edited the generated collector config by hand, re-apply your changes on
top of the regenerated file rather than keeping the old one: 0.167.0 exits on
the unknown `loki` exporter type.

---

### Observability stack: Jaeger 2.20 (v0.24.5)

The generated compose file now pins `jaegertracing/jaeger:2.20.0` (was 2.6.0,
whose Alpine 3.21 base is end of life). This only affects projects running the
`observability` profile. Regenerate to pick it up. Jaeger still starts with its
built-in all-in-one config (in-memory storage, OTLP on 4317/4318, UI on 16686),
so traces stored by the old container are dropped on restart, as before.

Do not move Jaeger past 2.20 by hand: 2.21 removed the HTTP endpoints the
provisioned Grafana Jaeger data source uses for its health check, service list
and search.

---

### Observability stack: Prometheus 3.17 (v0.24.4)

The generated compose file now pins `prom/prometheus:v3.17.0`, which fixes an
open redirect in the Prometheus UI and ships Go and `golang.org/x/net` security
fixes. This only affects projects running the `observability` profile.
Regenerate to pick it up. The generated `prometheus.yml` and the container
command are unchanged.

---

### Observability stack: Grafana 13.4 (v0.24.3)

The generated compose file now pins `grafana/grafana:13.4.0`, which fixes
CVE-2026-88965. This only affects projects running the `observability` profile.
Regenerate to pick it up. As with earlier minors, Grafana migrates the
`grafana-data` volume forward on first start, so going back to 13.3 needs a fresh
volume. If you call Grafana's annotations API yourself, the deprecated `alertId`
query parameter is gone; use `alertUID`.

---

### Observability stack: Grafana 13.3 (v0.24.0)

The generated compose file now pins `grafana/grafana:13.3.2`, which carries eighteen
CVE fixes. This only affects projects running the `observability` profile.
Regenerate to pick it up. As with 13.2, Grafana migrates the `grafana-data`
volume forward on first start, so going back to 13.2 needs a fresh volume. If you
customised `grafana.ini`, the `[marketplace]` section is now `[plugins_marketplace]`.

---

### Observability stack: Grafana 13.2 (v0.22.4)

The generated compose file now pins `grafana/grafana:13.2.4`. This only affects
projects running the `observability` profile. Regenerate to pick it up. Grafana
migrates the `grafana-data` volume forward on first start, so returning to 13.0
afterwards needs a fresh volume (`docker volume rm <project>_grafana-data`); the
provisioned datasources and dashboard are recreated from the generated files.

---

### Observability stack: Grafana image is now `grafana/grafana` (v0.22.3)

Grafana Labs stopped publishing `grafana/grafana-oss` after 13.0.2, so the
generated compose file now pins `grafana/grafana:13.0.11`, the same Open Source
edition with nine patch releases of security fixes. This only affects projects
running the `observability` profile. Regenerate to pick it up; the existing
`grafana-data` volume is reused as is. The old image can then be removed with
`docker image rm grafana/grafana-oss:13.0.2`.

---

### Request headers capped at 16 KiB, stalled transfers cut after 1 minute (v0.22.2)

v0.22.2 moves the embedded Caddy to 2.11.7, which brings three limits that
were not there before:

- **Request header block capped at 16 KiB** (it was Go's 1 MB default). Over
  HTTP/1.1 a larger request, for example from oversized cookies or a very
  large bearer token, gets `431 Request Header Fields Too Large` before any
  VibeWarden middleware runs. Over HTTP/2 the client sees a protocol error with
  no status code, so a browser reports a network error rather than a 431.
  `input_validation.max_header_size` and `max_header_count` have no effect
  above this cap.
- **Stalled uploads are cut after 1 minute.** A request whose body stops
  arriving for a minute is aborted. A slow but steady upload is not affected,
  only one that makes no progress at all. v0.22.2 itself failed open here: the
  WAF logged the timeout at error level and passed the request through to the
  upstream with an already-broken body. From v0.23.0 VibeWarden answers
  `408 Request Timeout` instead.
- **Clients that stop reading are cut after 1 minute.** A response write that
  makes no progress for a minute is aborted. A quiet SSE stream is not
  affected; only a client that has stopped draining its socket is.

No config change is required for typical session cookies, JWTs and clients.
Each limit has a key under `server:` (`max_header_bytes`, `read_idle_timeout`,
`write_idle_timeout`, and `read_header_timeout` for the header phase), with
`"0"` disabling a timeout; see [Configuration](configuration.md#server). The
keys arrive in v0.23.0; on v0.22.2 to v0.22.4 the limits are fixed. v0.23.0
also makes `server.idle_timeout: "0"` actually disable the keep-alive
timeout; before, the key was dropped and Caddy's 5-minute default applied.

---

### JWT mode: JWKS RSA keys larger than 4096 bits are rejected (v0.22.1)

v0.22.1 moves to `go-jose` 4.1.6, which fixes GHSA-mgcc-cww5-fp2q by
refusing to parse JWK RSA keys with a modulus above 4096 bits. If your
identity provider's JWKS endpoint serves such a key, tokens signed with it now
fail verification. No config change is required for 2048-, 3072- or 4096-bit
keys, which is what mainstream providers issue.

---

### `metrics:` → `telemetry:` (deprecated)

The `metrics:` block was replaced by `telemetry:` to reflect VibeWarden's move to
OpenTelemetry as the unified telemetry foundation.

**Automatic migration:** VibeWarden auto-migrates `metrics:` settings to `telemetry:`
at startup and logs a deprecation warning:

```
[WARN] config: "metrics" block is deprecated and will be removed in the next major version. Migrate to "telemetry:". See https://vibewarden.dev/docs/upgrading#metrics-telemetry
```

**Manual migration:** Update `vibewarden.yaml` before the next major release:

=== "Before (deprecated)"

    ```yaml
    metrics:
      enabled: true
      path: /_vibewarden/metrics
      labels:
        app: my-api
    ```

=== "After (current)"

    ```yaml
    telemetry:
      enabled: true
      prometheus:
        enabled: true
        path: /_vibewarden/metrics
      labels:
        app: my-api
    ```

Run `./vibew validate` after editing — it reports any remaining deprecated keys.

---

## Step-by-step upgrade procedure

The following procedure applies to any version bump.

1. **Read the release notes** for every version between your current version and the
   target. Look for entries marked **Breaking** or **Deprecated**.

    ```bash
    ./vibew version   # note your current version
    ```

    Release notes: [github.com/vibewarden/vibewarden/releases](https://github.com/vibewarden/vibewarden/releases)

2. **Back up your config** (if you keep `vibewarden.yaml` outside version control):

    ```bash
    cp vibewarden.yaml vibewarden.yaml.bak
    ```

3. **Apply any manual config changes** described in the release notes for breaking
   releases.

4. **Validate the updated config:**

    ```bash
    ./vibew validate
    ```

    Fix any reported errors before proceeding.

5. **Restart the stack:**

    ```bash
    ./vibew dev       # development
    # or
    docker compose up -d vibewarden   # production
    ```

6. **Verify:**

    ```bash
    ./vibew version
    ./vibew doctor
    ```

    `vibew doctor` runs a full health check and surfaces any post-upgrade issues.

---

## Rolling back

If an upgrade causes an unexpected issue, roll back by installing the previous version explicitly:

```bash
vibew upgrade vX.Y.Z-previous
```

This installs the specified version immediately. No uninstall step is needed.

!!! tip "Keep your old config backup"
    If you applied manual config changes for the upgrade, restore `vibewarden.yaml.bak`
    before rolling back the binary so the old version can parse the config correctly.

---

## Getting help

- [Troubleshooting guide](troubleshooting.md)
- [GitHub Discussions](https://github.com/vibewarden/vibewarden/discussions)
- [GitHub Issues](https://github.com/vibewarden/vibewarden/issues)
