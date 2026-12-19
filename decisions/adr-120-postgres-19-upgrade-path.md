# ADR-120: Lift the Postgres 17 pin — `postgres:19-alpine`, a one-shot logical dump/restore upgrade path, and the upstream `/var/lib/postgresql` mount shape

**Date**: 2026-12-19
**Issue**: #1656
**Status**: Accepted

## Context

ADR-113 §2 pinned `postgres:17-alpine` at every pin site and added a
`version-update:semver-major` ignore rule for `postgres`, with an explicit reopening
condition: *"Revisit when VibeWarden owns a migration path for the volume, or PG17
approaches EOL."* This ADR is that migration path. It supersedes ADR-113 §2 only; §1 (the
referenced-service-image licence ruling), §3 (Redis, already discharged by #1497) and §4
stand.

Upstream is at **PostgreSQL 19.0, released 2026-11-19**; `postgres:19-alpine` resolves to
19.0 and `postgres:18-alpine` to 18.7.

Six facts were established against the real images rather than from release notes alone.
Two of them contradict the premise ADR-113 reasoned from, and one is a trap no release
note mentions.

1. **The PG18+ official images moved `PGDATA`.** `postgres:17-alpine` has
   `PGDATA=/var/lib/postgresql/data` and `VOLUME /var/lib/postgresql/data`;
   `postgres:18-alpine` and `postgres:19-alpine` have
   `PGDATA=/var/lib/postgresql/<major>/docker` and `VOLUME /var/lib/postgresql`
   (docker-library/postgres#1259). VibeWarden's generated stack mounts
   `kratos-db-data:/var/lib/postgresql/data`, which under a 19 image is no longer the data
   directory at all.

2. **The failure mode is therefore not a catalog-version crashloop.** Verified by running
   `postgres:19-alpine` over a populated 17 volume mounted at `/var/lib/postgresql/data`:
   the entrypoint's `docker_error_old_databases()` detects old data (it scans
   `/var/lib/postgresql`, `/var/lib/postgresql/data` and `/var/lib/postgresql/*/docker` for
   `PG_VERSION`, and separately flags `/var/lib/postgresql/data` as an "unused
   mount/volume") and **exits 1 with a multi-paragraph explanation** before initdb runs.
   So the raw, unexplained error ADR-113 feared does not happen, and neither does silent
   re-initialisation — but the explanation points at docker-library issue threads, not at
   a VibeWarden procedure.

3. **Data checksums are a `pg_upgrade` problem only.** Verified: a 17 cluster reports
   `data_checksums = off`, a fresh 19 cluster reports `on`. ADR-113's blocking objection
   (that the escape hatch needs `initdb --no-data-checksums`) applies to `pg_upgrade`,
   which compares cluster checksum settings. A logical dump/restore does not compare them,
   so the objection disappears entirely with the mechanism chosen here, and the new
   cluster gets checksums on.

4. **Kratos v26.2.0 runs on PostgreSQL 19.** Verified end to end on real containers:
   `oryd/kratos:v26.2.0 migrate sql -e --yes` applies all **338** migrations against
   `postgres:19-alpine` with no error; `kratos serve` starts; `POST /admin/identities`
   creates an identity. Upstream's own CI matrix
   (`.github/workflows/ci.yaml` at tag `v26.2.0`) pins `postgres:18` — v26.2.0 was released
   2026-03-20, eight months before PG19 existed, so no Kratos release can claim 19 in its
   matrix. Untested-upstream is not the "concrete incompatibility" the issue requires to
   justify falling back to 18, and the behavioural check above is stronger evidence than a
   CI matrix. **Target is 19.**

5. **The whole upgrade was driven end to end before this ADR was written**, on
   `postgres:17-alpine` → `postgres:19-alpine`: create an identity through the Kratos admin
   API on 17 → stop the stack → start a throwaway cluster off the legacy volume inside a
   one-shot container and `pg_dump` it over a unix socket → restore into a fresh 19 cluster
   with `psql -v ON_ERROR_STOP=1` → `migrate sql -e --yes` reports *"Migrations already up
   to date, nothing to apply"* → **a password login through
   `POST /self-service/login?flow=…` returns an active session for the original identity.**
   26 tables and the identity row survive. This is the acceptance criterion, proven at
   design time; the dev stage's job is to make it a test.

6. **A fresh named volume is root-owned.** Mounting a new `kratos-db-dump` volume into a
   container running as `postgres` (uid 70) gives `pg_dump: error: could not open output
   file "/dump/kratos.sql": Permission denied`. Same class as ADR-117/ADR-119; the export
   service runs as root and drops to `postgres` with the image's own `gosu`. The server
   uid is **70 in both 17 and 19 alpine images**, so the legacy volume needs no ownership
   reconciliation.

### Release-note audit against what we actually run

`migrations/20260326120000_create_user_audit_log.up.sql` (UUID PK with
`gen_random_uuid()`, `VARCHAR`, `TIMESTAMPTZ DEFAULT NOW()`, `JSONB`, two plain indexes and
one partial index) and `internal/adapters/postgres/{audit,migration}.go`
(`jackc/pgx/v5` stdlib driver; `golang-migrate/migrate/v4` v4.20.1 with its `postgres`
driver over `lib/pq`, advisory-lock based) against the "Migration to Version 18" and
"Migration to Version 19" sections:

| Change | Majors | Effect on us |
|---|---|---|
| `initdb` enables data checksums by default | 18 | None under dump/restore (fact 3). New cluster is checksummed. |
| MD5 password auth deprecated, then warns on every successful auth | 18, 19 | None. The image's `password_encryption` is `scram-sha-256` and we never dump roles. |
| **`standard_conforming_strings` forced on in the server; pre-19 dumps taken with it `off` will not load** | 19 | **The one item that touches the mechanism.** Our exporter is a *17* `pg_dump`. Verified: the official image's 17 cluster reports `on` and the dump header carries `SET standard_conforming_strings = on;`. The export script asserts it anyway and refuses to dump otherwise — that is exactly the mitigation the release note names. |
| RADIUS auth removed; CR/LF banned in db/role/tablespace names; `btree_gist` inet/cidr opclass change; `MULE_INTERNAL` encoding removed | 19 | None. No RADIUS, names are `kratos`, no `btree_gist`, encoding is UTF8. |
| `max_locks_per_transaction` default 64 → 128 | 19 | None. We never set it; the generated `kratos-db` has no memory limit to collide with. |
| JIT off by default; TOAST compression default `pglz` → `lz4`; radix sort; parallel autovacuum | 19 | Neutral-to-positive. `lz4` applies to newly created tables, which is what a restore creates. |
| `VACUUM`/`ANALYZE` process inheritance children; unlogged partitioned tables disallowed; `COPY FROM` `\.` handling; AFTER-trigger role; full-text/`pg_trgm` collation provider | 18, 19 | None. No partitions, no inheritance, no triggers, no full-text search, no `pg_trgm`; `COPY` is only inside pg_dump output, which pg_dump and psql agree on. |
| `pg_stat_subscription_stats.sync_error_count` rename, wait-event renames, new system views | 19 | None. We query no system views. |

Kratos's own bundled migrations are covered by fact 4: all 338 apply on 19, which is a
stronger check than reading them. Our `user_audit_log` migration was additionally applied
by hand to a 19 cluster, followed by an insert using `gen_random_uuid()` — both succeed.

`golang-migrate` v4.20.1's postgres driver speaks only `pg_advisory_lock`,
`information_schema` lookups and a `schema_migrations` table; nothing in either migration
section touches those. It is exercised against 19 by
`internal/adapters/postgres/migration_integration_test.go` once its pin moves.

## Decision

Move the live pin to **`postgres:19-alpine`**, adopt upstream's **single mount at
`/var/lib/postgresql`** on a **new named volume**, and ship the migration as **two one-shot
services in the generated compose**: an always-present guard/restore on the new major, and
a profile-gated exporter on the old major. Remove the `postgres` Dependabot ignore rule.

### Why dump/restore, and why in compose

**`pg_upgrade` is rejected.** It needs both majors' binaries in one container. The official
images ship one major each, so the only single-image option is the third-party
`pgautoupgrade` image, which would either replace the official Postgres in every generated
stack or perform in-place surgery on the user's only copy of their identity store. In-place
is also what makes it unacceptable on its own terms: the acceptance criterion requires the
old data to stay recoverable until the new cluster is verified. Logical dump/restore
writes to a *different volume* and never mutates the source beyond a clean start/stop, so
rollback is "put the old tag and the old mount back".

**A `vibew db upgrade` CLI verb is rejected.** Since ADR-085/ADR-086 the production path is
`vibew bundle` on the dev machine and `docker compose up` on a host that has no `vibew`
binary. A CLI-driven migration cannot run where the data lives. The mechanism has to be
inside the bundle.

**Automatic-on-boot is rejected in favour of one documented command**, and this is the one
place the design deviates from ADR-119's shape. A fully automatic path means every fresh
stack pulls `postgres:17-alpine` (~291 MB uncompressed) for a container that exits
immediately, because Compose pulls images for every service in the dependency chain. The
exporter therefore sits behind the `pg-upgrade` profile, and the always-present importer
— which runs on the *new* image, so costs no extra pull — is what makes the omission safe:
it detects legacy data and **fails loudly with VibeWarden's own message and the exact
command to run**, while `depends_on` keeps `kratos-migrate` and `kratos` from touching the
empty new cluster. ADR-113 rejected "crashloop with a better error message" because the
user had no way out. Here there is exactly one way out, it is one command, it is printed
in the failure, and the old volume is untouched throughout.

### Domain model changes

None. No entity, value object, domain event, port or adapter is added or altered. This is
an infrastructure-template change plus one generate-time predicate.

### Ports (interfaces)

None.

### Adapters

`internal/adapters/postgres/*` is unchanged. The release-note audit found nothing to fix
(table above), so there is no code change and no known limitation to record.

### Application service

`internal/app/generate` renders two more artifacts behind a new predicate
`NeedsPostgresUpgradeScripts(cfg)` in `internal/app/generate/helpers.go`, true when the
generated stack owns its Postgres — the same condition the `kratos-db` service already
renders under:

```go
cfg.Auth.Mode == "kratos" && !cfg.Kratos.External && cfg.Database.ExternalURL == ""
```

No new service, no change to the use-case flow. A user-managed external Postgres
(`database.external_url`) is out of scope per the issue, and emitting upgrade scripts with
no `kratos-db` to upgrade would be a dangling artifact (the `NeedsOpenBaoConfig` rationale).

### File layout

New:

- `internal/config/templates/postgres-export.sh.tmpl` — rendered to
  `<bundle>/postgres/export.sh`, mode `0755`
- `internal/config/templates/postgres-import.sh.tmpl` — rendered to
  `<bundle>/postgres/import.sh`, mode `0755`

Both are `0755`, not `0750`: each re-execs itself as uid 70 through `gosu`, and on a
bind mount the file keeps its host owner and group, so uid 70 matches neither.
- `decisions/adr-120-postgres-19-upgrade-path.md` — this file
- `test/integration/postgres_upgrade_test.go` — behavioural 17 → 19 upgrade test
  (build tag `integration`)

Changed:

| File | Change |
|---|---|
| `internal/config/templates/docker-compose.yml.tmpl` | `kratos-db` → `postgres:19-alpine`, mount `kratos-db-store:/var/lib/postgresql`, ADR-113 pin comment replaced; new `kratos-db-export` and `kratos-db-import` services; `kratos-migrate` `depends_on` moves to `kratos-db-import`; `volumes:` gains `kratos-db-store` and `kratos-db-dump` and keeps `kratos-db-data` with a new comment; service-list header comment at the top of the file gains both services |
| `internal/app/generate/service.go` | render `postgres/export.sh` and `postgres/import.sh` under the new predicate, `0o750` each (mirrors the `openbao/init.sh` block) |
| `internal/app/generate/helpers.go` | `NeedsPostgresUpgradeScripts` |
| `docker-compose.yml` | `postgres:19-alpine`, mount moves to `postgres_data:/var/lib/postgresql`, pin comment replaced with a "dev data is disposable, run `docker compose down -v` if the container refuses to start" note. **No migration services** — this is the maintainers' stack, not a user artifact |
| `internal/config/templates/image_pins_test.go` | legacy-pin marker support + `TestPostgresLegacyExportPin_IsOneMajorBehindLive` (see Test strategy) |
| `internal/adapters/postgres/audit_integration_test.go`, `internal/adapters/postgres/migration_integration_test.go`, `internal/adapters/kratos/adapter_integration_test.go` | `postgres:17-alpine` → `postgres:19-alpine` |
| `internal/app/generate/service_test.go` | existing assertions on `kratos-db-data:/var/lib/postgresql/data` and the `kratos-db` depends_on edge |
| `.github/dependabot.yml` | delete the `postgres` ignore entry; the `ignore:` key goes with it (it was the last one), and the comment block above it is rewritten to say no compose major is held any more |
| `docs/postgres.md` | pin, mount path, and the "why 17 and not 18" note (lines ~476–485) |
| `docs/production-deployment.md`, `docs/examples/express.md`, `docs/examples/nextjs.md`, `docs/examples/django.md`, `docs/examples/rails.md` | pin **and** mount path in every hand-written compose snippet (`django.md` and `rails.md` have two Postgres services each) |
| `docs/upgrading.md` | new procedure + rollback section (below) |
| `decisions/README.md` | ADR-120 row; ADR-113's Notes cell marks §2 superseded |
| `CHANGELOG.md` | `[Unreleased]`, flagged as a behaviour change |

### Generated compose shape

```yaml
  # One-shot guard. Runs on every boot on the new major (no extra image pull).
  # On a fresh stack it exits immediately. On a stack whose data is still on the
  # old major it either restores the export or refuses to let the stack come up
  # with an empty database, printing the one command that fixes it.
  kratos-db-import:
    image: postgres:19-alpine
    user: "0:0"
    entrypoint: ["/bin/sh", "/postgres/import.sh"]
    command: []
    env_file:
      - ./.credentials
    environment:
      POSTGRES_DB: kratos
      POSTGRES_USER: kratos
      PGPASSWORD: ${POSTGRES_PASSWORD}
      PGHOST: kratos-db
      # How long import.sh waits for the new server, in seconds (default 120 when
      # unset or empty). Interpolated, so a slow host can raise it on the same
      # `docker compose up`; a bare shell variable never reaches the container.
      VIBEWARDEN_PG_WAIT_SECONDS: ${VIBEWARDEN_PG_WAIT_SECONDS:-}
    volumes:
      - kratos-db-data:/legacy:ro        # pre-v0.26 data, read-only: detection only
      - kratos-db-dump:/dump             # export output + markers
      - ./postgres/import.sh:/postgres/import.sh:ro
    depends_on:
      kratos-db:
        condition: service_healthy
    networks: [<internal>]
    restart: "no"

  # One-shot exporter on the OLD major, behind a profile so a fresh stack never
  # pulls it. Run by hand, once, with the stack down:
  #   docker compose --profile pg-upgrade run --rm kratos-db-export
  kratos-db-export:
    image: postgres:17-alpine  # vibewarden-legacy-pin: must match the data in kratos-db-data, not the live server
    profiles: [pg-upgrade]
    user: "0:0"
    entrypoint: ["/bin/sh", "/postgres/export.sh"]
    command: []
    environment:
      POSTGRES_DB: kratos
      POSTGRES_USER: kratos
    volumes:
      - kratos-db-data:/legacy           # read-write: pg_ctl needs to write WAL and a pid file
      - kratos-db-dump:/dump
      - ./postgres/export.sh:/postgres/export.sh:ro
    restart: "no"
```

`kratos-db` changes its tag, its mount, its comment and its healthcheck:

```yaml
    image: postgres:19-alpine
    volumes:
      # Upstream's 18+ layout: one mount at /var/lib/postgresql, which puts the
      # cluster in /var/lib/postgresql/19/docker. Majors sit side by side in one
      # volume, so the next major needs no new volume (ADR-120, docker-library/postgres#1259).
      - kratos-db-store:/var/lib/postgresql
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -h 127.0.0.1 -p 5432 -U kratos"]
```

The healthcheck probes TCP rather than the unix socket because `kratos-db-import` is the
first thing in this stack that waits on `service_healthy` and then connects over the
network. The upgrade is always the first boot of an empty new-major cluster, and on a
first boot the official entrypoint runs `initdb` and then a *temporary* server started
with `listen_addresses=''` — unix socket only — for `/docker-entrypoint-initdb.d`, stops
it, and only then starts the real server on TCP. The previous `pg_isready -U kratos` had
no `-h`, so it probed the socket and answered *"accepting connections"* during that
window: whenever a probe landed there, compose marked `kratos-db` healthy, `kratos-db-import`
started, and its first `psql` over `PGHOST` got `connection refused`, which under `set -eu`
exits non-zero, so `kratos-migrate` never ran and the stack came up with no identity service.

This is a race, not a certainty: the first probe fires one `interval` (5s) after start with
no `start_period`, so on a fast host init is usually over by then and the stack comes up
fine. It was observed in CI, and the window widens with host load, image cold-start and the
size of `/docker-entrypoint-initdb.d` — which makes it exactly the kind of failure that
shows up on someone else's machine, on the one boot per stack that carries their data.
Confirmed against `postgres:19-alpine` by holding the init phase open with a sleeping init
script: the socket probe reported *"accepting connections"* (exit 0) while
`pg_isready -h 127.0.0.1` reported *"no response"* and `psql -h 127.0.0.1` was refused.
`import.sh` also waits for the server itself before its first query, since a healthcheck
does not gate a script someone runs by hand during a recovery; that wait is bounded by
wall-clock `VIBEWARDEN_PG_WAIT_SECONDS` (default 120) with `pg_isready -t 1`, so the bound
the failure message prints is the bound the script keeps.

`kratos-migrate`'s `depends_on` moves from `kratos-db: service_healthy` to
`kratos-db-import: service_completed_successfully`. Ordering is not cosmetic: Kratos must
not create its schema in the new cluster before the restore runs. Verified that the
reverse order is harmless once the restore has happened — `migrate sql -e --yes` against
the restored database reports *"Migrations already up to date, nothing to apply"*.

Volumes: `kratos-db-store` (live, 19), `kratos-db-dump` (export + markers),
`kratos-db-data` **kept, not renamed, not deleted** — on an upgraded stack it is the only
pre-migration copy. All three are declared on fresh stacks too, so one template serves both
cases; on a fresh stack the latter two stay empty and may be removed, which
`docs/upgrading.md` says.

### `postgres/export.sh` (logic, not final text)

Runs as root, chowns `/dump` (fact 6), then drops to `postgres` with the image's `gosu`:

```sh
set -eu
LEGACY=/legacy; DUMP=/dump
EXPECTED_MAJOR=17                      # must equal this image's PG_MAJOR
DONE="$DUMP/.vibewarden-pg-export-complete"

[ -s "$LEGACY/PG_VERSION" ] || { echo "no legacy cluster in $LEGACY — nothing to export"; exit 0; }
[ -e "$DONE" ] && { echo "export already complete; remove the kratos-db-dump volume to redo it"; exit 0; }

have=$(cat "$LEGACY/PG_VERSION")
[ "$have" = "$EXPECTED_MAJOR" ] || fail "data is on major $have, this release exports only $EXPECTED_MAJOR — see docs/upgrading.md (skipping a major)"

# A second postmaster on one data directory corrupts it, and the shared-memory
# interlock cannot see a process in another container.
if [ -e "$LEGACY/postmaster.pid" ] && [ "${VIBEWARDEN_PG_FORCE_EXPORT:-}" != "1" ]; then
  fail "postmaster.pid present: another container may still have this volume. Run 'docker compose down' and retry. If the old stack crashed, re-run with: docker compose --profile pg-upgrade run --rm -e VIBEWARDEN_PG_FORCE_EXPORT=1 kratos-db-export (the variable must be passed with -e; a shell prefix does not reach the container)."
fi

chown postgres:postgres "$DUMP"
exec gosu postgres sh -c '... inner ...'
```

Inner, as `postgres`:

```sh
export PGDATA=/legacy
pg_ctl -D "$PGDATA" -o "-c listen_addresses='' -c unix_socket_directories=/tmp" -w -t 60 start
# Fail rather than produce a dump PG19 will not load (PG19 migration notes).
[ "$(psql -h /tmp -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc 'show standard_conforming_strings')" = on ] || fail ...
# Any database beyond the one VibeWarden creates was added by hand; we will not
# silently leave it behind.
extra=$(psql -h /tmp -U "$POSTGRES_USER" -d postgres -Atc "select datname from pg_database where datallowconn and not datistemplate and datname <> '$POSTGRES_USER' and datname <> '$POSTGRES_DB'")
[ -z "$extra" ] || fail "extra databases found: $extra — dump them yourself before upgrading"
pg_dump -h /tmp -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=plain --no-owner --no-privileges -f "$DUMP/kratos.sql"
# Row-count manifest: the import re-runs these counts and diffs them.
for t in $(psql -h /tmp -Atc "select tablename from pg_tables where schemaname='public' order by 1" -U "$POSTGRES_USER" -d "$POSTGRES_DB"); do
  printf '%s=%s\n' "$t" "$(psql -h /tmp -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "select count(*) from public.\"$t\"")"
done > "$DUMP/row-counts.env"
pg_ctl -D "$PGDATA" -m fast -w stop
touch "$DONE"
```

`pg_dumpall` is deliberately **not** used: its `CREATE ROLE`/`CREATE DATABASE` statements
collide with the role and database `initdb` has already created from `POSTGRES_USER`/
`POSTGRES_DB` in the new cluster, and swallowing those errors would mean restoring with
`ON_ERROR_STOP` off. A single-database `pg_dump` plus the extra-database guard above covers
every stack VibeWarden generates, loudly.

### `postgres/import.sh` (logic, not final text)

```sh
set -eu
RESTORED=/dump/.vibewarden-pg-restored
[ -e "$RESTORED" ] && exit 0
if [ ! -s /legacy/PG_VERSION ]; then exit 0; fi          # fresh stack
if [ ! -e /dump/.vibewarden-pg-export-complete ]; then
  cat >&2 <<EOE
ERROR: this stack's PostgreSQL data is still on major $(cat /legacy/PG_VERSION); the
       kratos-db service now runs 19, on a separate volume. Starting now would bring the
       stack up with an empty user database.

       Export your data first (your old volume is not modified):
         docker compose down
         docker compose --profile pg-upgrade run --rm kratos-db-export
         docker compose up -d

       Full procedure and rollback: https://vibewarden.dev/upgrading/
EOE
  exit 1
fi
# Refuse to restore over a database that is already in use.
n=$(psql -Atc "select count(*) from pg_tables where schemaname='public'" -U "$POSTGRES_USER" -d "$POSTGRES_DB")
[ "$n" = 0 ] || fail "target database already has $n tables — refusing to restore over it; see docs/upgrading.md"
psql -v ON_ERROR_STOP=1 --single-transaction -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f /dump/kratos.sql
# Verify, then mark. Counts are compared, not assumed.
<diff /dump/row-counts.env against fresh counts; fail on any mismatch>
touch "$RESTORED"
```

`--single-transaction` with `ON_ERROR_STOP=1` is what makes the restore all-or-nothing: a
failure leaves the target database empty and the service re-runnable, instead of a
half-restored cluster that would pass the "already has tables" guard on the next boot.
A single-database plain `pg_dump` contains no `CREATE DATABASE` and no
`CREATE INDEX CONCURRENTLY`, so it is transaction-safe.

### Sequence (upgraded stack)

1. User installs the new release and regenerates (`vibew generate` / `vibew bundle`), then
   deploys the bundle and runs `docker compose up -d`.
2. `kratos-db` initialises a **new, empty** 19 cluster in `kratos-db-store` at
   `/var/lib/postgresql/19/docker` and becomes healthy. The legacy volume is not mounted
   into it, so upstream's old-database check never fires.
3. `kratos-db-import` finds `/legacy/PG_VERSION` = 17 and no export, prints the block above
   and exits 1. `kratos-migrate` and `kratos` never start: nothing has been written.
4. User runs `docker compose down`, then
   `docker compose --profile pg-upgrade run --rm kratos-db-export`. Compose pulls
   `postgres:17-alpine` for the first time, the script starts a socket-only cluster off the
   legacy volume, dumps `kratos`, writes `row-counts.env` and the completion marker, stops
   the cluster cleanly, exits 0. The legacy volume is still a bootable 17 cluster.
5. `docker compose up -d`. `kratos-db` comes up healthy; `kratos-db-import` finds the
   export, confirms the target is empty, restores in one transaction, diffs the row counts,
   writes the restored marker, exits 0.
6. `kratos-migrate` runs and applies nothing (schema is current), `kratos` starts, the
   sidecar's `depends_on` gate opens, and the user's existing identities log in with their
   existing passwords.
7. Every later boot: `kratos-db-import` sees the restored marker and exits 0 immediately.

On a fresh stack only steps 2 and 7 happen, and `postgres:17-alpine` is never pulled.

### Error cases

| Case | Handling |
|---|---|
| Legacy data present, no export | `kratos-db-import` exits 1 with the procedure; `depends_on` stops Kratos from writing to the empty cluster. Nothing is lost, nothing is touched. |
| Legacy volume still mounted at `/var/lib/postgresql/data` (hand-edited compose, or the dev stack's old volume) | Upstream's `docker_error_old_databases()` exits 1 with its own explanation (fact 2). Verified. |
| Export run while another container holds the legacy volume | `postmaster.pid` guard refuses; `run --rm -e VIBEWARDEN_PG_FORCE_EXPORT=1` is the documented escape for a crashed old stack (the export service interpolates nothing, so the override has to be passed into the container). Two postmasters on one data directory is the one way this design could corrupt the source. |
| New server not accepting connections when the restore is due | `wait_for_server` polls with `pg_isready -t 1` against a wall-clock `VIBEWARDEN_PG_WAIT_SECONDS` deadline (default 120) and then exits 1 having written nothing, rather than failing part-way through. Both volumes are named in the message, and the next `docker compose up` retries. |
| Legacy data on a major other than 17 (user skipped a release) | Export refuses with the actual major and points at the skipping-a-major section of `docs/upgrading.md`. The legacy volume stays bootable by its own major, so the user can step through releases. |
| `standard_conforming_strings = off` on the source | Export refuses rather than produce a dump PG19 will not load. |
| Databases beyond `kratos` on the legacy cluster | Export refuses and names them. |
| Restore fails midway | `--single-transaction` rolls it back; no marker; service exits non-zero; `kratos-migrate` stays down. Re-runnable. |
| Target database already populated, no restored marker | Refuse. Restoring over a live database is the one irreversible thing in this flow. |
| User rolls back to 17, uses the stack, then re-upgrades | The stale markers make both one-shots no-ops, so the rollback-era writes would be silently dropped. Documented: remove the `kratos-db-dump` and `kratos-db-store` volumes to redo the migration. |
| `docker compose down -v` / `vibew down -v` after upgrading | Deletes `kratos-db-data` — the only pre-migration copy — along with everything else. Called out in `docs/upgrading.md` next to the existing certificate warning. |

### Test strategy

**Unit, on generated artifact content** (memory `feedback_artifact_tests`), in
`internal/app/generate/service_test.go`:

- the bundle contains `postgres/export.sh` and `postgres/import.sh`, both mode `0755` — uid 70 must be able to read them after gosu drops privileges
- compose contains `kratos-db-export` with `profiles: [pg-upgrade]`, `user: "0:0"`,
  `command: []`, the legacy mount **read-write** and the `postgres:17-alpine` pin
- compose contains `kratos-db-import` with the legacy mount **read-only** (`:ro`), the
  `postgres:19-alpine` pin, and `depends_on: kratos-db: service_healthy`
- `kratos-db` mounts `kratos-db-store:/var/lib/postgresql` and no longer mounts
  `kratos-db-data`
- `kratos-migrate` depends on `kratos-db-import: service_completed_successfully`
- `database.external_url` set, or `auth.mode` not `kratos`, or `kratos.external` ⇒ neither
  script and neither service is emitted
- `export.sh` asserts `standard_conforming_strings`, guards `postmaster.pid` and pins
  `EXPECTED_MAJOR=17`; `import.sh` restores with `--single-transaction` and
  `ON_ERROR_STOP=1` and prints the `--profile pg-upgrade` command
- `kratos-db`'s healthcheck probes TCP (`-h 127.0.0.1 -p 5432`), and `import.sh` calls
  `wait_for_server` *before* its first query. Both are artifact assertions on purpose: the
  end-to-end test only hits the init-phase race by chance, while these hold on every run.
  Each one matches the *code* and not the comment that explains it — the healthcheck
  assertion is anchored on the `test:` directive and the script assertions strip whole-line
  `#` comments first, because both the template comment and the script prose quote
  `pg_isready` and `-h 127.0.0.1` verbatim, which would otherwise satisfy a plain substring
  match after the flag was removed.

**Pin-drift guard**, `internal/config/templates/image_pins_test.go`: two tags for one image
name in one source currently makes `parseImagePins` and `templatePins` fail with *"all
services must share one tag"*, so the legacy pin needs an explicit exemption rather than a
silent one. Capture the trailing comment in `imagePinRe` (`(?:#(.*))?` instead of
`(?:#.*)?`), route lines whose comment contains `vibewarden-legacy-pin` into a separate
`legacyPins` map in both parsers, and add
`TestPostgresLegacyExportPin_IsOneMajorBehindLive`: parse the major out of the dev compose's
live `postgres` pin and out of the template's legacy pin and assert
`legacy == live - 1`. That is the invariant the exporter's correctness rests on — its
binaries must match the data it reads — and it is what forces the next major bump to move
the exporter with it instead of stranding it. Dependabot needs no new ignore rule, because
the legacy pin lives only in the template, which Dependabot cannot parse.

**Integration**, `test/integration/postgres_upgrade_test.go` (tag `integration`),
behavioural, following the sequence already executed by hand in fact 5:

1. Generate a bundle, start `postgres:17-alpine` on a **named volume** mounted at
   `/var/lib/postgresql/data`, run `oryd/kratos:v26.2.0 migrate sql -e --yes`, create an
   identity with a password through `POST /admin/identities`, stop both containers.
2. Run the **generated** `postgres/export.sh` (mounted from the bundle, not reimplemented
   in Go) in a root container with the legacy volume and a fresh dump volume.
3. Start `postgres:19-alpine` with a new volume at `/var/lib/postgresql`, then run the
   **generated** `postgres/import.sh`.
4. Assert `migrate sql` reports nothing to apply, and that a
   `POST /self-service/login?flow=…` with the original password returns an active session
   for the original identity. A row count is not enough; the acceptance criterion is that
   the identity can still log in.

Named volumes, not host bind mounts, for the same reason ADR-119 gives: Docker Desktop's
bind mounts ignore container uid, so a permission assertion passes with or without the fix.
The 17 pin in this file is not covered by `TestIntegrationTestImagePins_MatchDevCompose`
(the walker only covers `internal/`), which is the same gap `openbao_upgrade_test.go`
already has and is deliberate here — it must stay at 17.

**Manual, not skippable**: a fresh generated stack on 19 (Kratos migrates, a seeded user
logs in through the sidecar), and the full upgrade on a demo-app stack created on 17.

### New dependencies

**None.** No Go module. `postgres:19-alpine` replaces `postgres:17-alpine` (PostgreSQL
licence, a BSD-2 variant — on `CLAUDE.md`'s approved list even though, per ADR-113 §1,
referenced service images are not governed by it) and `postgres:17-alpine` stays as the
profile-gated exporter. `testcontainers-go` v0.45.0 (Apache 2.0) is already a dependency;
its postgres module mounts no volume, so the `PGDATA` move does not affect it, and the
`WaitForLog(…).WithOccurrence(2)` strategy still holds on 19 (verified: a 19 container logs
"database system is ready to accept connections" exactly twice, same as 17).

## Consequences

- **The Postgres hold is over and the Dependabot ignore list is empty.** PG majors flow as
  PRs again. The next one (20, expected autumn 2027) is a mechanical repeat of this ADR:
  bump the live pin, bump the legacy export pin to 19, update the `EXPECTED_MAJOR` in the
  export template, add an `docs/upgrading.md` section. `TestPostgresLegacyExportPin_IsOneMajorBehindLive`
  fails until the exporter moves with the server, so the chain cannot rot silently.
- **One volume rename, once.** Because `kratos-db-store` is mounted at
  `/var/lib/postgresql` rather than at a cluster directory, future majors land in
  `/var/lib/postgresql/20/docker` inside the *same* volume. That is also the layout
  `pg_upgrade --link` needs, so a future, faster in-place path stays open if an image with
  two majors ever becomes acceptable.
- **Upgrading costs one command and one extra image pull, and only on the upgrade path.**
  Fresh stacks never pull Postgres 17. A stack that skips a release cannot upgrade in one
  hop; that is the same deadline shape ADR-119 accepted, and it is the price of not
  carrying every historical major's binaries in the bundle forever.
- **Three volumes where there was one.** `kratos-db-data` and `kratos-db-dump` are dead
  weight on a fresh stack and a safety net on an upgraded one. Both are documented as
  removable once the new stack is verified; neither is deleted by VibeWarden.
- **ADR-113 §2 is superseded**, including its "revisit at PG17 EOL (November 2029)" trigger.
  §1's referenced-image licence ruling, §3 (discharged by #1497) and §4 stand unchanged.
- **The dev `docker-compose.yml` loses its data on this bump.** A maintainer with a
  pre-existing `postgres_data` volume gets upstream's old-database error and clears it with
  `docker compose down -v`. Deliberate: a loud ten-second fix beats a stack that quietly
  starts with an empty dev database.
- **`vibew doctor` is not taught about this.** A check for a stale local 17 volume was
  considered and dropped: `doctor` runs on the dev machine, the data usually lives on a
  deploy host, and the compose-level guard already covers both. If users still trip over it
  after this ships, that is the follow-up.
