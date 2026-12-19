# ADR-117: Non-root sidecar image — UID/GID 10001, `/root` kept as HOME, one-shot volume-ownership init

**Date**: 2026-12-19
**Issue**: [#1647](https://github.com/vibewarden/vibewarden/issues/1647)
**Status**: Accepted

---

## Context

Neither `Dockerfile` (dev-compose build) nor `Dockerfile.goreleaser` (released image)
has a `USER` directive, so `ghcr.io/vibewarden/vibewarden` runs its entrypoint as uid 0.
`docs/production-hardening.md:134` already claims the opposite ("The official VibeWarden
image runs as a non-root user by default"), which is false today.

#1646 fixed the five `examples/*/Dockerfile` app images. Those were trivial: a demo app
that serves on an unprivileged port and writes nothing. The sidecar is not trivial — it
binds :80, owns a persistent cert volume, and reads host-owned bind mounts. The PM spec
flagged four open questions; all four are answered below, each against a verified fact
rather than an assumption. Everything in §Verified facts was reproduced on Docker 29.9.3
while writing this ADR.

### Verified facts

1. **Binding :80 as non-root needs no capability under Docker.** Docker sets
   `net.ipv4.ip_unprivileged_port_start=0` in every container network namespace
   (moby 20.10+). Verified: `docker run --user 10001:10001 --cap-drop ALL alpine
   nc -l -p 80` listens successfully. So neither the compose `ports:` mapping nor a
   capability grant has to change. The `cap_add: NET_BIND_SERVICE` line in
   `docs/production-hardening.md` is not actually required and must stop claiming it is.
   Podman does not set that sysctl and is not a supported target anywhere in `docs/`,
   `README.md` or `llms-full.txt`; it is out of scope and noted as a caveat, not designed
   around.
2. **A *fresh* named volume inherits the image directory's ownership.** Verified: with
   `mkdir -p /root/.local/share/caddy && chown -R 10001:10001 /root` in the image, a new
   empty `vibewarden-data` volume mounts as `10001:10001` and is writable.
3. **An *existing* volume does not.** Verified: a pre-populated root-owned volume stays
   `0:0 0700` under the new image; the sidecar gets `Permission denied` on both read and
   write. This is the upgrade blocker, and it is the only one.
4. **`vibew add <plugin>` downgrades `vibewarden.yaml` from 0644 to 0600.** Verified on
   `main`: `vibew init` writes 0644 (`internal/app/generate/service.go:62`), then
   `vibew add waf` rewrites it through `internal/adapters/yamlmod/upsert.go:141`
   (`permConfig = 0600`) via tmp+rename, so the mode is replaced, not preserved.
   A 0600 host-owned bind mount is unreadable to uid 10001 — verified: `cat` returns
   `Permission denied`. **This breaks every project that has ever run `vibew add`.**
   It is invisible on macOS: Docker Desktop's VirtioFS remaps bind-mount ownership to the
   container user, so the same file reads fine there. Only a Linux host (the actual
   deployment target) shows the failure. The same class of bug is already recorded in
   `docker-compose.yml.tmpl`: OpenBao is pinned to 2.5.5 precisely because 2.6.0's
   non-root user "breaks seed-secrets writing back to the owner-only bind-mounted
   `.credentials` file".
5. **The image writes the plaintext admin token to disk today.**
   `buildAdminAuthHandlerJSON` (`internal/adapters/caddy/config_build.go`) embeds
   `AdminAuth.Token` verbatim in the Caddy JSON, and `caddy.Load` → `changeConfig`
   autosaves that JSON to `AppConfigDir()/autosave.json` on every load. Nothing ever
   reads it back (VibeWarden never uses `--resume`).
6. **`secrets.builtin.path` defaults to the relative `.vibewarden/secrets.enc`** and the
   runtime stage has no `WORKDIR`, so cwd is `/`. `builtin.Store.Health` calls
   `os.MkdirAll(filepath.Dir(path), 0700)` on every health check — under non-root with
   cwd `/` that fails and takes the secret store's health with it.
7. **`WORKDIR` cannot move.** `AddConfigPath(".")` + cwd `/` is how the documented
   `-v ./vibewarden.yaml:/vibewarden.yaml:ro` pattern resolves. It appears in
   `llms-full.txt:1586`, `docker-compose.yml:150`, `test/e2e/e2e_test.go:206`,
   `docs/production-deployment.md:144`, `docs/production-hardening.md:161` and four
   `docs/examples/*.md`. Changing `WORKDIR` breaks all of them.
8. **`make demo` / `make demo-tls` run the image as a generator over a host bind mount**
   (`docker run -v "$(CURDIR)/examples/demo-app:/work" -w /work <image> generate`), as
   does `examples/demo-app/README.md` (twice). Writing into a host-owned directory as
   uid 10001 fails on Linux, and any file it did create would be owned by 10001 on the
   host.

---

## Decision

### 1. UID/GID: `10001:10001`, named `vibewarden`, declared numerically

Both Dockerfiles create `vibewarden` with fixed gid/uid 10001 and end their final stage
with `USER 10001:10001`.

- 10001 is above the conventional host-user range (1000–9999), so it will not silently
  collide with a host account on a bind mount, and it matches the one explicit choice
  #1646 already made (`useradd --system --uid 10001`).
- The `USER` line is **numeric, not the name**: `docker inspect --format
  '{{.Config.User}}'` then reports `10001:10001`, and Kubernetes `runAsNonRoot` can
  verify it (it cannot resolve names). The named account still exists so `id` and `ls -l`
  are readable inside the container.
- This is now the convention for every vibewarden-owned image. Do not relitigate per
  image.

### 2. `HOME` stays `/root`; only the owner changes

The container path `/root/.local/share/caddy` is **not** renamed. The non-root user owns
`/root`.

This looks odd and is deliberate. `cfg.TLS.StoragePath` defaults to
`/root/.local/share/caddy` (`internal/config/load_raw.go:85`) and is emitted as Caddy's
top-level `storage.root`. Renaming the path means a user whose compose file still mounts
`vibewarden-data:/root/.local/share/caddy` (an old bundle, a hand-edited compose, any of
the four `docs/examples/*.md` stacks) would run a new binary that writes certs to an
**unmounted** path: certs silently lost on every container recreate, and repeated ACME
issuance against the Let's Encrypt rate limit. That is strictly the worst outcome
available in this issue, and it is entirely avoided by changing ownership only. A rename
is possible later as its own migration-bearing change; this ADR is not it.

Concretely, in both final stages:

```dockerfile
RUN addgroup -g 10001 -S vibewarden \
 && adduser -u 10001 -S -G vibewarden -h /root -s /sbin/nologin vibewarden \
 && mkdir -p /root/.local/share/caddy /root/.config/caddy /.vibewarden \
 && chown -R 10001:10001 /root /.vibewarden \
 && chmod 700 /root /root/.local/share/caddy /.vibewarden
ENV HOME=/root
USER 10001:10001
```

`ENV HOME=/root` is explicit rather than inherited from `/etc/passwd`, because a compose
`user: "10001:10001"` override bypasses the passwd lookup and would leave `HOME=/`;
`caddy.AppDataDir()` would then fall back to `./caddy` and write certs into the rootfs.
`/.vibewarden` covers fact 6 (relative `secrets.builtin.path` with cwd `/`) and preserves
exactly today's semantics for it — writable, ephemeral, not volume-backed.
`WORKDIR` is unchanged (fact 7).

### 3. Writable-path inventory (the AC's "every path the image writes to")

| Path | Writer | Treatment |
|---|---|---|
| `/root/.local/share/caddy` | certmagic cert storage (volume-mounted when `tls.enabled`) | pre-created, chown 10001, chmod 700 |
| `/root/.config/caddy/autosave.json` | `caddy.Load` → `changeConfig` autosave | **writing stopped** — see §4 |
| `/.vibewarden/secrets.enc` | `builtin.Store` (`secrets.store: builtin`) | pre-created, chown 10001, chmod 700 |
| `/tmp` | Go `os.CreateTemp` | already 1777, no change |
| `secrets.inject.env_file` | secrets plugin | user-supplied path — documented as "must be writable by uid 10001" |

### 4. Disable Caddy's config autosave

`assembleTopLevelConfig` (`internal/adapters/caddy/config_build.go`) gains:

```go
caddyCfg["admin"] = map[string]any{"config": map[string]any{"persist": false}}
```

This is in scope under the AC's "any other writable path the image uses", and it is the
right call independently of the user change: it removes a writable-path requirement, it
makes the documented `read_only: true` hardening recipe work without an error log on
every reload, and per fact 5 it stops writing the plaintext admin token to a file nobody
reads. The admin *endpoint* is left alone — narrowing or disabling it is a separate
decision, not this one.

### 5. Existing-volume upgrade: a one-shot `vibewarden-init` service

Both compose templates gain a one-shot service that aligns volume ownership before the
sidecar starts, and the sidecar gains a `depends_on:
vibewarden-init: {condition: service_completed_successfully}`.

```yaml
  vibewarden-init:
    image: {{ .SidecarImage }}
    user: "0:0"
    entrypoint: ["/bin/chown", "-R", "10001:10001", "/data"]
    command: []
    volumes:
      - vibewarden-data:/data
    networks:
      - {{ .InternalNetworkName }}
    restart: "no"
```

Verified end to end: seeded a root-owned volume holding a cert file, brought the stack
up, and the non-root sidecar read the pre-existing file and wrote a new one. `command: []`
is load-bearing — without it the image's `CMD ["serve"]` is appended to the `chown`
argument list and the container exits non-zero.

Why this and not the alternatives:

- **A root entrypoint that chowns then drops privileges** (gosu/su-exec) leaves
  `.Config.User` empty and fails the issue's own `docker inspect` acceptance criterion.
  Rejected.
- **A documented manual `docker run --rm -v … chown` step** fails the AC "upgrades in
  place … without failing to start". Rejected as the primary mechanism; it survives as
  the remediation text in §6 for hand-rolled and non-compose deployments.
- The service reuses `{{ .SidecarImage }}`, so there is no second image to pull and it
  stays pinned to the same version as the sidecar (ADR-106).
- It is a no-op on fresh volumes, so it also covers any runtime whose volume driver does
  not propagate image-directory ownership (fact 2 is a Docker behaviour, not a guarantee).
- It is gated on `{{ if .TLS.Enabled }}` in `docker-compose.yml.tmpl` (same gate as the
  volume) and unconditional in `sidecar-compose.yml.tmpl` (where the volume is
  unconditional).
- It runs as root, briefly, by design. The long-running process is the one that matters
  and it is non-root. The service can be dropped in a later major once the v0.24.x
  population has turned over; that is a deliberate future cleanup, recorded here so the
  next reader knows it is removable rather than load-bearing forever.

### 6. Startup preflight — fail before ACME, never silently

Hand-rolled compose files, Helm, and `vibew eject` output have no `vibewarden-init`. For
those, the sidecar must say exactly what is wrong instead of erroring deep inside
certmagic after an ACME round trip.

New outbound port, new adapter, new application service:

```go
// internal/ports/fsprobe.go
type FSProbe interface {
    ProbeWritableDir(ctx context.Context, dir string) error
    ProbeReadableFile(ctx context.Context, path string) error
}
```

- Adapter `internal/adapters/fsprobe/probe.go` — create-and-remove a probe file for the
  directory check, `os.Open` for the file check.
- App service `internal/app/preflight/service.go` —
  `NewService(probe ports.FSProbe, logger *slog.Logger)` with
  `CheckTLSPaths(ctx, cfg *config.Config) error`. It resolves the effective storage
  directory (`cfg.TLS.StoragePath`, else `caddy.AppDataDir()`) and, when
  `cfg.TLS.CertPath`/`KeyPath` are set, their readability. On failure it returns a typed
  error whose message names the current euid and the exact remediation:
  `docker run --rm -v <project>_vibewarden-data:/data alpine chown -R 10001:10001 /data`.
- Wired in the composition root: `cmd/vibewarden/wiring_serve.go`, immediately after the
  `logger.Info("VibeWarden starting", …)` call and before the database-migration block,
  **and** in the multisite path (`cmd/vibewarden/wiring_serve_multisite.go`). It must
  precede `registry.InitAll` and therefore `caddy.Load`.

A port+adapter rather than a direct `os.WriteFile` in the TLS plugin: CLAUDE.md puts all
I/O behind adapters, and this way the error text is unit-testable with a fake instead of
a temp directory and a `chmod`. `internal/plugins/tls/monitor.go` reads the storage path
directly today; that is not a precedent worth extending.

**No new log event type.** The failure surfaces as a fatal startup error plus an
`slog.Error`. `schema/v1/event.json` is public API (CLAUDE.md) and is not touched.

The cert/key readability check also covers the real remaining bind-mount case:
`tls.provider: external` with a 0600 root-owned key file mounted in.

### 7. Config-file mode: preserve it on in-place edits

Fact 4 is a hard blocker — without this fix the non-root sidecar cannot read its own
config on any Linux host after a single `vibew add`.

New helper `internal/adapters/atomicfile/write.go`:

```go
// WriteAtomic writes data to path via tmp+rename, preserving path's existing
// mode when it exists and using fallback when it does not.
func WriteAtomic(path string, data []byte, fallback os.FileMode) error
```

Call sites migrated:
- `internal/adapters/yamlmod/upsert.go` `writeDoc` (currently `0600` + rename).
- `internal/adapters/proposal/applier.go:72` (same downgrade, via the MCP/proposal path).

Preserving the existing mode is correct behaviour for an atomic in-place editor
regardless of containers, and it keeps the 0644 that `vibew init` already produces. The
alternative — hardcoding 0644 in `yamlmod` — was rejected: it would *widen* permissions on
a file a user had deliberately locked down.

`internal/app/scaffold/service.go`'s `permConfig = 0600` is **not** changed; it is only
used for `.gitignore`, which is never mounted.

#### 7b. Bundle paths the sidecar mounts

`vibew bundle` has the same problem one layer out, on the artifact that actually reaches a
server. Its `writeFile` helper wrote every bundle file `0600` under `DirPerm` (`0700`),
which covers four mounted paths:

| Bundle path | Mounted as | Needed by uid 10001 |
|---|---|---|
| `vibewarden.yaml` (single-app) | `/etc/vibewarden/vibewarden.yaml:ro` | read |
| `.sidecar/global.yaml` | `/etc/vibewarden/global.yaml:ro` | read |
| `sites/` | `/etc/vibewarden/sites:ro` | read + traverse (`sites.LoadSites` does a `ReadDir`) |
| `sites/<project>/vibewarden.yaml` | inside that mount | read, plus traverse on `sites/<project>/` |

The single-app case is also a *regression within the bundle itself*: the generator writes
that file `0644` and the merged-config write overwrote it at `0600` immediately after.

Two new constants in `internal/app/bundle/perms.go`, `MountedFilePerm` (`0644`) and
`MountedDirPerm` (`0755`), with a `writeMountedFile` helper. Scope rules:

- Only the four paths above are widened. `.env`, `.credentials`, both `docker-compose.yml`
  files and the bundle root keep the owner-only defaults. The mounted configs hold
  `${ENV}` references, not resolved secrets, so world-read discloses nothing.
- `.sidecar/` itself stays `0700`: a *file* bind mount is resolved by dockerd as root, so
  the container never traverses the host directory. Only a *directory* mount
  (`../sites`) exposes its own mode to the container.
- The mode is applied with an explicit `os.Chmod`, not by passing a wider mode to
  `os.WriteFile`/`os.MkdirAll`. Neither changes an existing file or directory, and the
  common case is re-bundling over a bundle an earlier vibew wrote `0600`/`0700` — the fix
  has to repair, not just get fresh bundles right.

`rsync -az` (`internal/adapters/ssh/executor.go`) implies `-p`, so the modes survive the
transfer to the server.

Rejected: chowning the bundle to 10001. The host user has to keep editing `.env` and
re-running `vibew bundle`, and a non-root `vibew` cannot chown to another uid anyway.

### 8. `make demo` and the demo README run the image as the current host user

`Makefile` (`demo`, `demo-tls`) and `examples/demo-app/README.md` (two blocks) add
`--user $(shell id -u):$(shell id -g)` / `--user "$(id -u):$(id -g)"` to the
`docker run … generate` invocations, so generated files land host-owned. `generate`
writes only under `-w /work` and reads a host-readable `vibewarden.yaml`, so no HOME
access is needed and an arbitrary uid with no passwd entry is fine.

### 9. CI ruleset — unchanged, and why (PM open question 4)

`.github/workflows/security.yml` loads `p/golang`, `p/owasp-top-ten` and `p/secrets`;
none is a Dockerfile pack, so `missing-user` never surfaced in CI. `p/dockerfile` is
**not** added. The repo's chosen enforcement for Dockerfile invariants is already a
hermetic Go test (#1646's `TestExampleDockerfiles_FinalStageDropsRoot`), which runs in
`make check` with no network and no ruleset drift; `p/dockerfile` would additionally
flag the deliberately instructional snippets in `docs/`. The regression test in §File
layout is the enforcement mechanism.

---

## File layout

Changed:

```
Dockerfile                                       # user, dirs, ENV HOME, USER 10001:10001
Dockerfile.goreleaser                            # same final-stage block
docker-compose.yml                               # dev stack: mount config at /etc/vibewarden/
internal/config/templates/docker-compose.yml.tmpl        # vibewarden-init + depends_on
internal/config/templates/sidecar-compose.yml.tmpl       # vibewarden-init + depends_on
internal/adapters/caddy/config_build.go          # admin.config.persist: false
internal/adapters/yamlmod/upsert.go              # writeDoc -> atomicfile.WriteAtomic
internal/adapters/proposal/applier.go            # -> atomicfile.WriteAtomic
cmd/vibewarden/wiring_serve.go                   # preflight wiring
cmd/vibewarden/wiring_serve_multisite.go         # preflight wiring
Makefile                                         # demo, demo-tls: --user
docs/production-hardening.md                     # Non-root user, read_only, cap_add sections
docs/production-deployment.md                    # volume-ownership note on upgrade
examples/demo-app/README.md                      # --user on both generate blocks
CHANGELOG.md                                     # [Unreleased], flagged BEHAVIOR CHANGE
decisions/README.md                              # ADR-117 index row
```

New:

```
internal/ports/fsprobe.go
internal/adapters/fsprobe/probe.go
internal/adapters/fsprobe/probe_test.go
internal/adapters/atomicfile/write.go
internal/adapters/atomicfile/write_test.go
internal/app/preflight/service.go
internal/app/preflight/service_test.go
test/integration/nonroot_upgrade_test.go
decisions/adr-117-non-root-sidecar-image.md
```

Extended, not new — the sidecar regression test joins the #1646 test it mirrors, reusing
its `fromRe`/`userRe`: `internal/config/templates/example_dockerfiles_test.go` gains
`TestSidecarDockerfiles_FinalStageDropsRoot` (and its header comment, which currently
says the repo-root Dockerfiles "are deliberately absent", is corrected).

---

## Sequence

Startup, TLS enabled, existing root-owned volume:

1. `docker compose up` starts `vibewarden-init` (root), which chowns `/data` to
   10001:10001 and exits 0. No-op if already aligned.
2. Compose starts `vibewarden` as uid 10001 once the init container has completed
   successfully.
3. `runServe` loads the config from the bind mount — readable because §7 keeps it 0644.
4. Preflight (§6) probes the effective cert-storage directory, and the configured
   cert/key files when `tls.provider` supplies them. On failure it returns a fatal error
   naming the euid and the `chown` remediation; nothing has touched ACME yet.
5. Plugins init, `buildProxyConfig` runs, `assembleTopLevelConfig` emits
   `storage.root = /root/.local/share/caddy` and `admin.config.persist = false`.
6. `caddy.Load` starts the :80 challenge/redirect listener and the `server.port`
   listener; :80 binds without any capability (fact 1). No autosave write occurs.
7. certmagic reads the existing cert from the volume. No reissuance, no ACME traffic.

---

## Error cases

| Case | Behaviour |
|---|---|
| Volume still root-owned (hand-rolled compose, Helm, `vibew eject`) | Preflight fatal error naming the euid and the exact `chown` command. No ACME attempt. |
| `vibewarden.yaml` left at 0600 by an older CLI on a Linux host | Config load fails with the existing "loading config" error; §7 prevents new occurrences. Documented in the CHANGELOG entry as a one-line `chmod 644 vibewarden.yaml` fix for anyone upgrading the stack before the CLI. |
| `tls.cert_path`/`key_path` mounted 0600 root-owned (`provider: external`) | Preflight fatal error naming the unreadable file. |
| `vibewarden-init` fails (volume driver refuses chown) | `depends_on: service_completed_successfully` holds the sidecar down; compose reports the init container's exit code. Better than a half-started sidecar. |
| `secrets.inject.env_file` points outside the writable set | Existing secrets-plugin error, unchanged; documented as a uid-10001 writability requirement. |
| Rootless Podman (unsupported) | :80 may fail to bind because the sysctl is absent. Documented as a known caveat with the `--sysctl net.ipv4.ip_unprivileged_port_start=0` workaround. Not designed around. |

---

## Test strategy

**Unit (`make check`, hermetic):**
- `TestSidecarDockerfiles_FinalStageDropsRoot` — both repo-root Dockerfiles' final stage
  sets a non-root `USER`. Also asserts the uid is consistent across all four files that
  name it (two Dockerfiles, two compose templates) against a single test constant, so a
  future edit cannot drift the init-service chown away from the image's `USER`.
- `internal/adapters/atomicfile` — mode preserved on an existing 0644 file, on an existing
  0600 file, and fallback used for a new file.
- `internal/adapters/yamlmod` — regression: a 0644 `vibewarden.yaml` is still 0644 after an
  upsert. This is the test that would have caught fact 4.
- `internal/app/preflight` — table-driven against a fake `ports.FSProbe`: writable dir,
  unwritable dir, missing cert file, unreadable key file, TLS disabled (skip). Asserts the
  remediation command appears in the error.
- `internal/adapters/caddy` — `assembleTopLevelConfig` emits
  `admin.config.persist == false`.

**Integration (`make integration`, `//go:build integration`, Docker required):**
- `test/integration/nonroot_upgrade_test.go` — seed a named volume with a cert file owned
  `0:0 0700` (simulating a v0.24.x deployment), record its fingerprint, bring up the
  generated stack built from the current tree with `tls.provider: self-signed`, then
  assert (a) the sidecar is serving TLS, (b) the cert served has the same fingerprint, and
  (c) no new cert file was created.

  The AC asks for "starts a stack on the old image, upgrades to the new one". Pulling
  `ghcr.io/vibewarden/vibewarden:v0.24.5` would pin the test to a version, add a ~50 MB
  network pull, and need updating every release. Seeding the volume reproduces the one
  property that actually differs (root ownership of pre-existing cert material) and proves
  the same thing hermetically. Deviation is deliberate; recorded here so review does not
  read it as an unmet criterion.

**Manual, on a Linux host, before the PR is marked ready** (none of this reproduces on
macOS — fact 4):
1. `docker inspect <locally built image> --format '{{.Config.User}}'` → `10001:10001`.
2. `vibew init && vibew add waf && vibew up` with `tls.provider: self-signed`, then
   `curl -k https://localhost:8443/` — proves the 0644 config fix and the :80/:8443 binds.
3. `make demo-tls`, then `ls -l examples/demo-app/.vibewarden/generated` → files owned by
   the host user.

---

## New dependencies

None. `chown` is alpine's busybox applet, already in both base images; `addgroup`/`adduser`
are too. No Go module added.

---

## Consequences

- **Breaking for anyone with tooling against the root-owned volume layout.** A script that
  `docker exec`s into the sidecar and writes, or that assumes cert files are uid 0, breaks.
  Flagged as a behaviour change in the CHANGELOG.
- **Every TLS-enabled generated stack gains a service.** `docker compose ps` shows an
  exited `vibewarden-init`. That matches the existing one-shots (`kratos-migrate`,
  `seed-secrets`, `seed-users`), and `vibew status` has no per-service enumeration that
  would read the exited container as a failure — the dev must confirm that, not assume it.
- **`/root` owned by a non-root user is permanently odd-looking.** §2 is the reason; the
  Dockerfiles carry a comment saying so, because the obvious "tidy-up" rename is the one
  change that silently loses certs.
- **Config files stay world-readable on the host.** `vibewarden.yaml` holds `${ENV}`
  references, not plaintext secrets (those live in `.credentials` at 0600, env, or
  OpenBao), and `vibew bundle` already warns about sensitive files (ADR-094). If
  `vibewarden.yaml` ever gains plaintext secrets, this ADR's §7 has to be revisited
  alongside that change.
- **Podman stays unsupported, now with a concrete reason.** The sysctl difference is
  recorded so a future Podman decision starts from a fact.
- The non-root switch does not, by itself, satisfy `read_only: true`; §4 removes the one
  rootfs write that stood in its way, which makes the documented recipe honest for the
  first time.
