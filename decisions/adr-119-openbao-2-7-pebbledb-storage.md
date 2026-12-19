# ADR-119: Lift the OpenBao 2.5.x hold — 2.7.4, `pebbledb` storage, and a one-shot `openbao-init` migration service

**Date**: 2026-12-19
**Issue**: #1655
**Status**: Accepted

## Context

The generated stack pins `quay.io/openbao/openbao:2.5.5` at three sites (dev
`docker-compose.yml`, two services in `internal/config/templates/docker-compose.yml.tmpl`)
and is held there by two Dependabot ignore rules (`quay.io/openbao/openbao` and
`openbao/openbao`, #1291, reaffirmed #1505). The hold was taken for two stated reasons:
2.6.0 switches the image's default user to non-root, and 2.6.0 deprecates the `file`
storage backend that `internal/config/templates/openbao-config.hcl.tmpl` declares for the
prod profile.

2.5.x receives no further patches: upstream's twelve most recent releases are 2.6.x/2.7.x,
with 2.7.4 released 2026-12-17 and 2.6.6 (the previous line) on 2026-11-19. Every generated
stack therefore runs its secrets backend on an abandoned image.

Four facts were established against the real images rather than from release notes alone,
and three of them contradict the premise the hold was taken on:

1. **2.7.0 removed the `file` storage backend outright** (`command/server: Remove file
   storage backend support`, GH-3879) — it is not "deprecated but functional". Verified:
   `quay.io/openbao/openbao:2.7.4 server` against the current generated `config.hcl` exits
   with `unknown storage type file`. The prod profile cannot start on 2.7.x unchanged.
2. **The same upstream PR introduced `pebbledb`** as the non-HA durable single-server
   backend. `internal/command/commands.go` registers exactly four server backends in 2.7.4:
   `inmem`, `raft`, `postgresql`, `pebbledb`. `file` survives only in
   `internal/command/operator_migrate.go:169`, which registers it as a migration source,
   and the 2.7.0 notes schedule *that* for removal in 2.8.0.
3. **2.5.5 already runs the server as uid 100.** The container's default *user* is root,
   but the image entrypoint has always ended with `su-exec openbao` when started as root.
   `docker exec ob255 ps` reports `openbao  bao server …`, and a data volume written by
   2.5.5 is owned by `100:1000`. So the openbao *server* needs no ownership
   reconciliation across this upgrade, and ADR-117's chown-init pattern is needed here for
   a different reason than the issue assumed (see 4).
4. **The real non-root breaks are two, not one.** (a) `seed-secrets` overrides the
   entrypoint with `sh`, so it never reaches the `su-exec` line and the container user is
   what runs the script: root on 2.5.5, uid 100 on 2.6+, which is what breaks the
   write-back into the owner-only (`0600`, host-uid-owned) bind-mounted `.credentials`.
   (b) A named volume mounted at a path that does **not** exist in the image is created
   root-owned, and the entrypoint only chowns `/openbao/config`, `/openbao/logs` and
   `/openbao/file`. Verified: a fresh volume at `/openbao/data` yields
   `error initializing storage of type pebbledb: failed to open database: open
   /openbao/data/LOCK: permission denied`.

The whole upgrade path was then driven end to end on real containers: 2.5.5 + `file` ->
init + unseal + `kv put` -> stop -> offline `bao operator migrate` to `pebbledb` ->
2.7.4 -> unseal with the *same* key -> `bao kv get` returns the original value, and
`bao kv list` still shows the path. Fresh-stack flow on 2.7.4 was driven separately:
`operator init -status` exits 2 before init and 0 after, `operator init -format=json`
still emits `unseal_keys_b64` and `root_token`, `bao status` still exits 2 while sealed,
`secrets enable` and `kv put/get` work.

### API and CLI compatibility across 2.6 and 2.7

Every OpenBao surface this repo touches, checked against the 2.6.0 and 2.7.0 release notes
and, where behavioural, against the running images:

| Caller | Surface | 2.6/2.7 status |
|---|---|---|
| `internal/adapters/openbao` | `POST /v1/auth/approle/login` | Unchanged. AppRole stays built in (only kerberos/ldap/radius auth left the binary in 2.7.0). |
| `internal/adapters/openbao` | `POST /v1/auth/token/renew-self` | Unchanged; 2.7.0 only *adds* `revoke-self` for wrapping tokens. |
| `internal/adapters/openbao` | `GET`/`POST /v1/<mount>/data/<path>` (KV v2) | Unchanged. |
| `internal/adapters/openbao` | `GET`/`LIST`/`DELETE /v1/<mount>/metadata/<path>` | Unchanged. |
| `internal/adapters/openbao` | `GET /v1/sys/health` + `uninitcode`/`sealedcode`/`standbyok` | Unchanged; the 200/429/503 mapping the adapter and both healthchecks rely on still holds. |
| `internal/adapters/openbao` | `GET /v1/database/creds/<role>` | Unchanged. The *database* secret engine stays built in; only the **LDAP** secret engine moved to `openbao-plugins`. |
| `internal/adapters/openbao` | `POST /v1/sys/leases/{renew,revoke}` | Unchanged. |
| `internal/adapters/openbao` | `X-Vault-Token` header | Unchanged. |
| `internal/adapters/apikey/openbao_validator.go` | KV v2 read via `ports.SecretStore` | No direct HTTP; covered by the KV v2 rows. |
| `seed-secrets.sh.tmpl` | `bao operator init -status` (exit 0/2) | Verified unchanged on 2.7.4. |
| `seed-secrets.sh.tmpl` | `bao operator init -key-shares -key-threshold -format=json` | Verified: `unseal_keys_b64` and `root_token` still present. 2.6.0 removed `stored_shares` from `sys/init`, which this never sent. |
| `seed-secrets.sh.tmpl` | `bao operator unseal <key>` | Verified unchanged. |
| `seed-secrets.sh.tmpl` | `bao status` (exit 2 when sealed) | Verified unchanged; 2.7.0 only adds `-field`. |
| `seed-secrets.sh.tmpl` | `bao secrets enable -path=… -version=2 kv`, `bao kv put` | Verified unchanged. |
| `scripts/bootstrap-openbao.sh` (dev only) | `POST /v1/sys/mounts/{secret,database}`, `PUT /v1/sys/policies/acl/vibewarden`, `POST /v1/sys/auth/approle`, `POST /v1/auth/approle/role/vibewarden`, `GET …/role-id`, `POST …/secret-id` | Unchanged. |
| `openbao-config.hcl.tmpl` | `storage "file"` | **REMOVED in 2.7.0.** The one breaking change. |
| `openbao-config.hcl.tmpl` | `listener "tcp"` (`address`, `tls_disable`), `api_addr` | Unchanged. |
| `vibew secret get/put/list` | `internal/app/secret` over the adapter above | No separate surface. |

Not applicable to this repo, listed so the audit is closed rather than silent: the removal
of the built-in `pkcs11`/`awskms`/`azurekeyvault`/`gcpckms`/`ocikms`/`alicloudkms` seals
(we use Shamir), `operator generate-root` moving to `sys/generate-root-token` (never
called), the Go module path move to `/v2` (we link nothing), the dropped architecture-specific
image tags (we pin the multi-arch tag), and the removed `VOLUME` instructions (we use
compose-managed named volumes).

## Decision

Move both pin sites to **`quay.io/openbao/openbao:2.7.4`**, migrate the prod profile's
storage from the removed `file` backend to **`pebbledb`**, and reconcile the two non-root
breaks with a **one-shot `openbao-init` service** (prod profile only) plus **`user: "0:0"`
on `seed-secrets`**. Remove both Dependabot ignore rules.

`pebbledb` over `raft` and `postgresql`: it is the backend upstream shipped *in the same
PR* that removed `file`, it is a drop-in `path`-only stanza with no `node_id`, no
`cluster_addr` and no cluster listener, and the sidecar is by constitutional decision a
single local process, so `raft`'s HA machinery buys nothing and `postgresql` would couple
the secret store to a service that only exists in kratos mode.

### Domain model changes

None. This is an infrastructure-template change; `internal/domain/secret` and
`internal/ports/secrets.go` are untouched, and so is the `SecretStore` port and every
adapter behind it.

### Ports (interfaces)

None.

### Adapters

`internal/adapters/openbao/adapter.go` is unchanged — every endpoint it calls is
compatible (table above). No adapter code changes in this ADR.

### Application service

`internal/app/generate` gains two more generated artifacts behind the predicate that
already gates `openbao/config.hcl` (`NeedsOpenBaoConfig`, i.e. OpenBao store **and**
`profile: prod`). No new predicate, no new service, no change to the use-case flow.

### File layout

New:

- `internal/config/templates/openbao-migrate.hcl.tmpl` — rendered to
  `<bundle>/openbao/migrate.hcl`
- `internal/config/templates/openbao-init.sh.tmpl` — rendered to
  `<bundle>/openbao/init.sh`, mode `0750`
- `test/integration/openbao_upgrade_test.go` — behavioural 2.5.5 -> 2.7.4 upgrade test
  (build tag `integration`)

Changed:

- `internal/config/templates/openbao-config.hcl.tmpl` — `storage "pebbledb" { path = "/openbao/data" }`
- `internal/config/templates/docker-compose.yml.tmpl` — pin at both existing sites,
  new `openbao-init` service (third site, same pin), `depends_on` on the `openbao`
  service, `user: "0:0"` on `seed-secrets`, new `openbao-store` volume
- `internal/app/generate/service.go` — render the two new artifacts
- `docker-compose.yml` — pin, and replace the stale hold comment
- `.github/dependabot.yml` — delete both OpenBao ignore rules and their comments
- `internal/app/generate/service_test.go` — the four assertions that pin
  `openbao-data:/openbao/file`, `storage "file"` and `/openbao/file`
- `docs/upgrading.md`, `docs/secret-management.md`, `CHANGELOG.md`

Deliberately **not** changed: `internal/config/templates/seed-secrets.sh.tmpl` (its CLI
calls are all compatible; only the compose service's `user` moves), and
`scripts/bootstrap-openbao.sh`.

### Generated prod-profile compose shape

```yaml
  # One-shot: reconcile the pebbledb volume's ownership and, on a stack created
  # before <version>, migrate the old `file`-backend data into it. Exits before
  # openbao starts. `bao operator migrate` is an offline operation.
  openbao-init:
    image: quay.io/openbao/openbao:2.7.4
    user: "0:0"
    entrypoint: ["/bin/sh", "/openbao/init.sh"]
    command: []
    volumes:
      - openbao-data:/openbao/file          # legacy file-backend data (migration source)
      - openbao-store:/openbao/data         # pebbledb data (live)
      - ./openbao/init.sh:/openbao/init.sh:ro
      - ./openbao/migrate.hcl:/openbao/migrate.hcl:ro
    networks: [<internal>]
    restart: "no"

  openbao:
    image: quay.io/openbao/openbao:2.7.4
    # ... unchanged apart from:
    volumes:
      - openbao-store:/openbao/data
      - ./openbao/config.hcl:/openbao/config/config.hcl:ro
    depends_on:
      openbao-init:
        condition: service_completed_successfully

  seed-secrets:
    image: quay.io/openbao/openbao:2.7.4
    # From 2.6.0 the image's default user is uid 100. This service overrides the
    # entrypoint with `sh`, so it never reaches the entrypoint's `su-exec openbao`
    # line and the container user is what runs the script — it must stay root to
    # write the generated root token and unseal key back into the 0600,
    # host-uid-owned bind-mounted .credentials file.
    user: "0:0"
```

Volumes: `openbao-data` is **kept, not renamed and not deleted** — on an upgraded stack
it is the only copy of the pre-migration data. `openbao-store` holds the live pebbledb
store. Both are mounted on fresh stacks too, so one template serves both cases; on a fresh
stack `openbao-data` stays empty and the user may remove it (documented in
`docs/upgrading.md`).

`openbao/migrate.hcl`:

```hcl
storage_source "file" {
  path = "/openbao/file"
}
storage_destination "pebbledb" {
  path = "/openbao/data"
}
```

`openbao/init.sh` (logic, not final text):

```sh
set -eu
LEGACY=/openbao/file; STORE=/openbao/data
MARKER="$STORE/.vibewarden-storage-migrated"
mkdir -p "$STORE"
if [ ! -e "$MARKER" ]; then
  if [ -d "$LEGACY/core" ]; then
    if [ -e "$STORE/CURRENT" ]; then
      echo "ERROR: both file-backend data and an initialized pebbledb store exist ..." >&2
      exit 1
    fi
    bao operator migrate -config=/openbao/migrate.hcl
  fi
  printf '%s\n' "migrated-at=$(date -u +%FT%TZ)" > "$MARKER"
fi
chown -R openbao:openbao "$STORE"
```

The marker is written on the fresh path as well, so the legacy branch is evaluated exactly
once per stack. `chown` runs on every boot (the store is tiny) and uses the **name**
`openbao:openbao`, not `100:1000`, because this is a third-party image whose uid is not
ours to pin — unlike ADR-117, where 10001 is a VibeWarden convention.

### Sequence (prod profile, upgraded stack)

1. `docker compose up` starts `openbao-init` first (nothing depends on it in reverse).
2. The script finds no marker and a `core/` directory under `/openbao/file`, and no
   `CURRENT` under `/openbao/data`.
3. `bao operator migrate` copies every key from the file backend into pebbledb. The copy
   is at the storage layer with no decryption, so the barrier keyring travels with it and
   the unseal key and root token already in `.credentials` stay valid.
4. The script writes the marker and chowns `/openbao/data` to `openbao:openbao`, then exits 0.
5. `openbao` starts, reports `Storage: pebbledb`, and comes up sealed.
6. `seed-secrets` (root) waits for `/v1/sys/health`, finds `operator init -status` == 0,
   re-unseals with `OPENBAO_UNSEAL_KEY` from `.credentials`, and re-seeds the KV paths.
7. The sidecar's `depends_on` gate opens and `vibew secret get/put/list` work as before.

On a fresh stack, step 2 finds no `core/` and skips straight to the marker + chown; step 6
takes the `operator init` branch.

### Error cases

| Case | Handling |
|---|---|
| `bao operator migrate` fails midway | No marker is written; `openbao-init` exits non-zero and `depends_on` keeps `openbao` from starting on a half-migrated store. Re-running is safe: migrate overwrites destination keys and can resume with `-start`. |
| Legacy data **and** an initialized pebbledb store, no marker | Fail loudly with a message pointing at `docs/upgrading.md`. Silently migrating would overwrite a live store with stale data. |
| Fresh `/openbao/data` volume without the init service | `failed to open database: open /openbao/data/LOCK: permission denied` — the reason the init service is not optional. |
| `.credentials` not writable by the seed container | Already an explicit `ERROR:` exit in `seed-secrets.sh`; `user: "0:0"` is what prevents it. |
| User jumps 2.5.5 -> 2.8.x directly, skipping this release | The file backend is gone as a migrate source in 2.8.0 and the data is stranded. Called out in `docs/upgrading.md`; nothing in the code can recover it. |

### Test strategy

Unit (`internal/app/generate`), asserting generated **artifact content**, not function
calls (memory `feedback_artifact_tests`):

- prod bundle contains `openbao/migrate.hcl` with both stanzas, and `openbao/init.sh`
  mode `0750`
- `openbao/config.hcl` declares `storage "pebbledb"` with `path = "/openbao/data"`
- compose contains the `openbao-init` service with `user: "0:0"`, `command: []`, both
  volume mounts, and the `depends_on` edge from `openbao`
- compose gives `seed-secrets` `user: "0:0"`
- dev profile emits neither `openbao-init`, nor `openbao/config.hcl`, nor either new file
- existing assertions on `openbao-data:/openbao/file`, `storage "file"` and `/openbao/file`
  are updated, not deleted

`internal/config/templates/image_pins_test.go` needs no change and must stay green: the
third pin is the same image name, so `TestTemplateImagePins_MatchDevCompose` covers it
once both files move together.

Integration (`test/integration/openbao_upgrade_test.go`, tag `integration`), behavioural
per the acceptance criterion:

1. Create a named volume, boot `2.5.5` with the **generated** 2.5.5-shaped `config.hcl`
   fixture, `operator init`, `unseal`, `kv put secret/infra/postgres password=…`, stop.
2. Run the **generated** `openbao/init.sh` (mounted from the bundle the test generates,
   not reimplemented in Go) in a root container with both volumes and `migrate.hcl`.
3. Boot `2.7.4` with the **generated** `openbao/config.hcl`, as the image's default user.
4. Unseal with the key captured in step 1 and assert `kv get` returns the original value.

Two traps make the shape non-negotiable: the test must use **named volumes, not host bind
mounts**, because Docker Desktop's bind mounts ignore uid (a uid-100 container writes a
`0600` host-uid-owned file on macOS, so a bind-mounted permission assertion passes with or
without the fix, while in a named volume it correctly fails); and it must mount the
generated artifacts rather than copies, or it stops testing what ships.

### New dependencies

None. No Go module is added. `quay.io/openbao/openbao` is MPL-2.0 (`/licenses/mozilla.txt`
in the image), identical to the 2.5.5 pin it replaces; per ADR-113 the approved-license
list governs linked and redistributed code, not referenced service images, so the licence
posture is unchanged. `testcontainers-go` (Apache 2.0) is already a dependency.

## Consequences

- The prod profile's secret store changes on-disk format. The migration is one-way in
  practice (no `pebbledb` -> `file` path exists on 2.7.x), which is why the legacy volume
  is kept rather than deleted.
- There is a hard deadline attached: `file` disappears as a migration source in OpenBao
  2.8.0. Stacks that skip this release and later jump to 2.8.x cannot recover their
  secrets. That is the strongest argument for doing the migration now rather than parking
  on the still-patched 2.6.x line.
- A third compose service joins the generated prod stack. It is a one-shot that exits, and
  it reuses the openbao pin, so there is no extra image to pull and nothing new to keep in
  version sync beyond what `image_pins_test.go` already enforces.
- Running `seed-secrets` as `user: "0:0"` is a deliberate, scoped exception to the non-root
  direction ADR-117 set for VibeWarden's **own** image. It applies to a one-shot init
  container on localhost whose entire job is writing a host-owned file; the long-term fix
  is for `.credentials` not to need a container write-back at all, which is a separate
  piece of work.
- Both Dependabot ignore rules go, so OpenBao minors and majors flow again and the next
  break surfaces as a PR rather than as a silent hold. The 2.8.0 removal of the `file`
  migrate source is harmless once this ships, because no generated stack will still be on
  `file`.
- `docs/upgrading.md` carries the first VibeWarden-managed data migration for a
  third-party service's storage. The pattern (one-shot root init container, marker file,
  legacy volume retained) is reusable for the Postgres major-version hold (#1656), which
  needs the same shape with `pg_upgrade` in place of `bao operator migrate`.
