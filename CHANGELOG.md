# Changelog

All notable changes to VibeWarden are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Versioning follows [Semantic Versioning](https://semver.org/).

Future releases are generated automatically via [goreleaser](https://goreleaser.com/).
This initial entry was written by hand to summarise the work leading up to v0.1.0.

---

## [Unreleased]

## [v0.25.0] - 2026-12-19

### Changed

- **chore(deps): `next` 16.5.1 -> 16.5.2 in `examples/nextjs` (#1651).** Patch release, example only.
- **chore(#1497): the generated rate-limit store container is Valkey (BSD-3), not Redis.** Discharges the holding measure ADR-113 §3 left open. `redis:7-alpine` is RSALv2 / SSPLv1 and `redis:8-alpine` adds AGPLv3, so no Redis tag is on the approved license list and pinning 7 bought no license improvement; `valkey/valkey:9-alpine` (Linux Foundation fork of Redis 7.2.4, BSD-3-Clause, 9.2.2 today) is a permissive drop-in at 21.2 MB against `redis:8-alpine`'s 39.0 MB. Moved at all three pin sites: the dev `docker-compose.yml`, `internal/config/templates/docker-compose.yml.tmpl` (also `command: ["valkey-server", ...]` and healthcheck `["CMD", "valkey-cli", "ping"]`), and the `tcredis.Run` literal in `internal/adapters/ratelimit/redis_adapter_integration_test.go`. **No config key is renamed**: the compose service, the `redis` profile and every `rate_limit.redis.*` config key keep the `redis` name, because they name a RESP endpoint rather than a vendor, and renaming the service would break every stack pointing `rate_limit.redis.address` at `redis:6379`. The data volume **is** renamed, `redis-data` -> `valkey-data`, and the rename is load-bearing: Valkey 9 refuses the RDB base file `redis:7-alpine` writes under `--appendonly yes` (`Can't handle RDB format version 12`), exits 1, crash-loops under `restart: unless-stopped` and never reports healthy, which keeps the entire generated stack down through the sidecar's `depends_on: redis: {condition: service_healthy}`. A fresh volume sidesteps that. Verified against the real image rather than by rendering: `valkey/valkey:9-alpine` ships `redis-cli` and `redis-server` compatibility symlinks (so the old healthcheck would also have worked, but the native names are what upstream supports), `valkey-cli ping` answers `PONG`, and it logs `* Ready to accept connections tcp`, which is exactly what the testcontainers redis module's `wait.ForLog` matches — so the whole Redis integration suite drives the Valkey image unchanged, including the `EVAL`'d token-bucket script. The `redis` `version-update:semver-major` ignore rule is **removed** from `.github/dependabot.yml`; `valkey/valkey` is pinned in the dev compose, so the `docker-compose` ecosystem tracks it with no exemption and `image_pins_test.go` holds the template and the integration test to it. The go-redis client stays. Regenerating swaps the container and starts it on an empty `valkey-data` volume; token buckets have a TTL of minutes, so nothing is worth carrying over, but the old AOF file is not merely irrelevant: loading it is fatal, which is why the volume name moves. The old `redis-data` volume is orphaned and safe to delete (`docker volume rm <project>_redis-data`); see the `docs/upgrading.md` entry.
- **chore(deps): bump `otel/opentelemetry-collector-contrib` 0.123.0 -> 0.167.0 in the generated stack (#1644).** The second image on the hand-audited list in `image_pins_test.go`, held back in #1641 because the config needed work first. Three component changes across 0.124–0.167, all of which only surface when the container boots: the contrib `loki` exporter was removed in 0.131.0 (open-telemetry/opentelemetry-collector-contrib#41413) and 0.167.0 exits on the unknown type, so logs now go to Loki's native OTLP endpoint (`http://loki:3100/otlp`) through the core `otlp_http` exporter; the `batch` processor was deprecated in 0.167.0 and is replaced by `queue_batch` with the same 10s flush and 1024-item batch; and the `otlphttp`/`otlp` exporter types were renamed to `otlp_http`/`otlp_grpc` in 0.144.0, with the old aliases warning at every startup. The generated `loki-config.yml` now sets `allow_structured_metadata: true` explicitly — Loki rejects OTLP log pushes without it, and the logs pipeline depends on it rather than on the upstream default staying `true`. Nothing else in the config needed changing: the `otlp` receiver was not renamed, `health_check` and the `prometheus` exporter (`endpoint`, `const_labels`) still take the same keys, the default `translation_strategy` still appends suffixes so `vibewarden_requests_total` keeps its name, and `service::telemetry::{logs,metrics}::level` are unchanged. Verified on a real stack, not just by rendering: `validate` from the 0.167.0 image accepts the new config and rejects the old one; the generated stack boots with an empty collector log (level `warn`, so a deprecation warning would show); and an OTLP push of all three signals lands as `vibewarden_requests_total{source="otel_collector"}` on `:8889`, a `{service_name="vibewarden"}` stream in Loki, and a `vibewarden` service in Jaeger. **Regenerating is required**, since the collector config and the image must move together; see the new `docs/upgrading.md` entry for the LogQL label change (`job="vibewarden"` -> `service_name="vibewarden"`) on the collector's own log streams. The dashboard's log panels read the Promtail streams (`{service="vibewarden"}`) and are unaffected. The image stays on the hand-audited list: the dev stack still has no OTLP pipeline to pin it against.
- **chore(deps): drop two stale `.trivyignore` entries, `quic-go` 0.63.0 -> 0.64.0 and `golang.org/x/crypto` 0.61.0 -> 0.62.0 (#1643).** Both suppressions were for vulnerabilities no longer in the scanned graph. `CVE-2026-116587` (`go-jose/v3` 3.0.5) went away with the `smallstep/certificates` 0.31.0 bump in #1637: `go mod why -m github.com/go-jose/go-jose/v3` reports the main module does not need it and it is gone from `go.sum` (closes #1612). `CVE-2025-41249` (spring-core) only ever applied to `examples/spring-boot`, which is on Spring Boot 4.2.0; its `spring-boot-dependencies` POM pins Spring Framework 7.1.0, well past the 6.2.11 fix, and a Trivy scan of `examples/spring-boot/pom.xml` is clean. The three `docker/docker` entries stay (still v28.5.2, no v29 Go module). Also verified for #1429: `github.com/google/cel-go` is out of the graph entirely and `cel.dev/cel-go` is at v0.32.0, past the v0.29.0 fix for GHSA-gcjh-h69q-9w9g, so no change was needed. `quic-go` stops at v0.64.0, not the v0.66.0 the audit proposed: v0.65.0 removed `http3/qlog.DefaultConnectionTracer`, which Caddy v2.11.9 calls in `listeners.go`, so both v0.65.0 and v0.66.0 fail to compile. v0.64.0 is the ceiling for this Caddy and is worth taking on its own: it makes HTTP/3 header, trailer and response-header buffers grow as data arrives instead of allocating on the peer's advertised HEADERS frame length (quic-go#5886), plus congestion-control and path-MTU fixes. `x/crypto` 0.62.0 is dependency-only for us (no direct import). Neither bump pulled coupled modules, no new module paths, licenses unchanged (BSD-3-Clause). Trivy and `govulncheck ./...` are clean with the entries removed.

- **ADR-109 condition 5 is satisfied (closes #1467).** The MPL-2.0 waiver for `go-sql-driver/mysql` required upstream remediation to stay tracked, with #1467 owning the filing. No filing was needed: [smallstep/nosql#68](https://github.com/smallstep/nosql/issues/68), "Remove MPL2.0 licensed dependency", already exists and is open. The ADR now links it instead of carrying an open precondition, and names the one event that lapses the condition (the upstream issue being closed as won't-fix).

### Fixed

- **fix(#1521): WebSocket connections are no longer torn down after 30 seconds, `resilience.retry` no longer bricks upgrade routes, and an unauthenticated upgrade gets `401` instead of `302`. BEHAVIOR CHANGE on the last one.** #512 shipped `docs/websockets.md` and never satisfied its own "test WebSocket proxy pass-through" criterion, so nothing had ever driven an `Upgrade` handshake through the sidecar's own chain. Doing so turned up two live defects. **(1)** `resilience.timeout` defaults to `30s` and the handler is installed whenever the value is `> 0`, i.e. in every default install. It derives a `context.WithTimeout` that Caddy's `handleUpgradeResponse` goroutine watches (`select { case <-req.Context().Done(): … }; backConn.Close()`), and the timer fires on its own schedule regardless of the handler still being blocked in the tunnel — so **every WebSocket on a default configuration died after 30 s** and the app saw an unexplained disconnect. `docs/websockets.md` asserted the exact opposite ("HTTP request timeouts … do **not** apply to established WebSocket connections") while stating it correctly for SSE 60 lines further down, so the file contradicted itself; the timeouts section and the summary table are rewritten. `server.write_timeout` was ruled out as a second cause: Go's `conn.hijackLocked()` calls `rwc.SetDeadline(time.Time{})`. **(2)** With `resilience.retry.enabled: true` an upgrade was silently bricked rather than merely unretried: a handshake is a `GET`, so it was buffered in `retryResponseWriter`, which implements neither `http.Hijacker` nor `Unwrap`; Caddy's hijack therefore failed with `http.ErrNotSupported`, `handleUpgradeResponse` returned without tunnelling, and `buf.flush()` still committed a bare `101 Switching Protocols` — the client completed the handshake and hung forever. Both handlers now delegate an upgrade request untouched (unwrapped writer, unmodified request context), the same early-return shape `RetryHandler` already used for non-idempotent methods. Adding `Unwrap()` to `retryResponseWriter` would have been the *wrong* fix — hijacking past a writer whose `101` is still in memory writes frames to a connection on which no response line was ever sent — so a buffering writer stays deliberately opaque and the handler in front declines the request class. Separately, kratos-mode `AuthHandler` answered a missing or invalid session with `http.Redirect(…, 302)` on every path, but a browser's `WebSocket` constructor never follows a redirect and surfaces an opaque failure with no status, so the app could not tell "not logged in" from "server down" — `docs/websockets.md` had promised `401` since #512. An unauthenticated **upgrade** now gets `middleware.WriteErrorResponse(…, 401, "unauthorized", …)` with no `Location`; normal requests keep redirecting to the login UI, unchanged. Detection is one pure predicate, `middleware.IsUpgradeRequest`, matching Caddy's own `upgradeType` test (`Connection` carries the `upgrade` token, case-insensitive across the comma-separated list, **and** `Upgrade` is non-empty); no new port, no domain change, no new dependency. Coverage is behavioural rather than shape-asserting: `TestCaddyHandlers_UpgradeSurvivesChain` composes the real handler structs in the order `buildCatchAllHandlers` emits them, serves them over `httptest.NewServer`, and drives a hand-written handshake over a raw `net.Dial` against an innermost handler reproducing Caddy 2.11.9's exact `WriteHeader(101)` + `ResponseController.Hijack()` idiom — asserting `101`, a byte-identical bidirectional round-trip, and that `X-User-Id`/`X-User-Email`/`X-User-Verified`/`X-User-Role` reach the upstream while a client-sent `X-User-*` is stripped. `TestCaddyHandlers_UpgradeChainOrderMatchesProduction` pins that composition against `buildCatchAllHandlers` so it cannot drift into a synthetic stack, and an integration-tagged test boots real embedded Caddy through `adapter.Start` with a 1 s `resilience.timeout` and asserts the tunnel still carries bytes after 2 s. Verified both tests fail on the pre-fix code. **The architectural invariant test was the root cause of the misses and is extended**: `test/architecture/response_writer_flush_test.go` only inspected structs that *embed* `http.ResponseWriter`, and both offenders hold a named field or none at all, so it now also matches named `http.ResponseWriter` fields and any struct declaring `WriteHeader`, then splits the result — transparent wrappers must declare `Flush` and `Unwrap`; deliberately buffering ones (`caddy.retryResponseWriter`, `middleware.bufferingResponseWriter`) are an explicit allowlist that must declare **neither** `Unwrap` nor `Hijack`, and a stale allowlist entry fails the test. Also: `make integration` ran only `./test/integration/`, so every integration-tagged test co-located with the Caddy adapter had **never executed**; the target now runs `./internal/adapters/caddy/` first (no Docker needed). That surfaced three stale test expectations, all pre-existing on `main` and all test-side, now repaired — `TestAdapter_Integration_SelfSignedTLS` dialled `127.0.0.1` against a route carrying a host matcher for its domain, `TestAdapter_Integration_HealthCheckNotProxiedToKratosOrUpstream` polled `/` for readiness and so recorded its own upstream hit, and `TestAdapter_Integration_MetricsEndpoint` asserted client_golang-era `go_goroutines` against an OTel exporter that emits a series only once recorded. ADR-118.

### Security

- **feat(security): the published sidecar image runs as uid/gid 10001, not root (#1647). BEHAVIOR CHANGE — an existing cert volume needs a one-time chown, which generated stacks now do for you.** Neither `Dockerfile` nor `Dockerfile.goreleaser` had a `USER` directive, so `ghcr.io/vibewarden/vibewarden` ran its entrypoint as uid 0 while `docs/production-hardening.md` already claimed the opposite. Both final stages now create a `vibewarden` account at uid/gid 10001 and end with `USER 10001:10001` — numeric, so `docker inspect --format '{{.Config.User}}'` reports `10001:10001` and Kubernetes `runAsNonRoot` can verify it. ADR-117 locks 10001 as the convention for every vibewarden-owned image. **No compose port mapping or capability grant was needed**: Docker sets `net.ipv4.ip_unprivileged_port_start=0` in every container network namespace, so uid 10001 binds :80 and :443 even with `cap_drop: ALL` (verified on Docker 29.9.3) — the `cap_add: NET_BIND_SERVICE` line `docs/production-hardening.md` and `llms-full.txt` carried was factually wrong and is corrected rather than relied on. Rootless Podman does not set that sysctl and is not a supported target; it is now recorded as a known caveat with the workaround. **The cert path is deliberately unchanged** (`/root/.local/share/caddy`, with `/root` now owned by 10001): renaming it would make an old compose file mount the volume where the new binary no longer writes, silently losing certs and forcing ACME reissuance — see ADR-117 §2 before "tidying" it. Upgrades are handled in two layers. Both compose templates gain a one-shot `vibewarden-init` service (same image, `user: "0:0"`, `entrypoint: ["/bin/chown","-R","10001:10001","/data"]`, `command: []` — load-bearing, or the image's `CMD ["serve"]` is appended to the chown argv) with the sidecar held behind `condition: service_completed_successfully`; a fresh named volume inherits the image directory's ownership, but an already-populated one does not, which is the whole upgrade blocker. For hand-written compose files, Helm and `vibew eject` output there is a new startup preflight (`internal/app/preflight` over a new `ports.FSProbe` and `internal/adapters/fsprobe`) that probes the effective cert-storage directory and any `tls.cert_path`/`key_path`, and fails naming the euid and the exact `docker run … chown -R 10001:10001 /data` **before** anything touches ACME, so a forgotten chown costs a restart rather than a rate-limit slot; it is wired into both the single-site and multisite serve paths. Two problems the image change exposed are fixed alongside it. `vibew add <plugin>` rewrote `vibewarden.yaml` at `0600` (`yamlmod`'s tmp+rename replaced the `0644` that `vibew init` writes), and a `0600` host-owned bind mount is unreadable to uid 10001 — so the sidecar could not read its own config after a single `vibew add`, on any Linux host; it stayed invisible on macOS because Docker Desktop's VirtioFS remaps bind-mount ownership. Writes now go through a new `internal/adapters/atomicfile` helper that preserves an existing file's mode (also applied to the MCP/proposal applier, which had the same downgrade), with a mode-assertion regression test that would have caught it. `vibew bundle` carried the same class of bug one layer out, and on the path that actually ships to a server: it overwrote the generator's `0644` bind-mounted `vibewarden.yaml` at `0600`, and wrote `.sidecar/global.yaml`, every `sites/<project>/vibewarden.yaml` and the `sites/` directories the sidecar mounts read-only as owner-only too — so the non-root sidecar on a deployed Linux stack could not read its global config, and could not even traverse into a site directory to find the per-site one. Those paths now get `MountedFilePerm` (`0644`) under `MountedDirPerm` (`0755`), applied with an explicit `chmod` rather than a wider `WriteFile`/`MkdirAll` mode, because neither touches an existing file or directory and re-running `vibew bundle` has to repair a bundle an earlier vibew left closed. Nothing else is widened: `.env`, `.credentials`, both compose files and the bundle root keep owner-only modes, and the mounted configs hold `${ENV}` references rather than resolved secrets. `rsync -az` preserves the modes on transfer. And `caddy.Load` autosaved the full Caddy JSON — which embeds the admin token in plaintext — to `$HOME/.config/caddy/autosave.json` on every load, with nothing ever reading it back; `admin.config.persist: false` is now emitted on both the single-site and multisite paths, which also removes the one rootfs write that stood in the way of the documented `read_only: true` recipe. `make demo`, `make demo-tls` and both `docker run … generate` blocks in `examples/demo-app/README.md` pass `--user "$(id -u):$(id -g)"`, since they run the image as a generator over a host bind mount. Enforcement is a hermetic Go test rather than a new CI ruleset (matching #1646): `TestSidecarDockerfiles_FinalStageDropsRoot` pins both Dockerfiles' final-stage `USER` and `ENV HOME`, and `TestComposeTemplates_InitServiceUIDMatchesImage` pins the init service's chown to the same uid across all four files that name it. `test/integration/nonroot_upgrade_test.go` drives the whole upgrade on a real Docker daemon: a stack issues a self-signed cert, the volume is made root-owned to reproduce a v0.24.x deployment, startup without the init step is asserted to fail with the remediation and no issuance attempt, and after the init container's exact argv the *same* certificate fingerprint is served with every pre-existing file byte-identical. It seeds the volume rather than pulling `:v0.24.5` — same property, no version pin, no 50 MB fetch. Confirmed (not assumed) that neither `vibew status` nor `vibew dev` reads the exited `vibewarden-init` container as a failure: both match the sidecar service name exactly. `docs/upgrading.md` gains the full upgrade entry.
- **chore(security): the five example Dockerfiles drop root, and `examples/` is scanned by Trivy (#1646).** `examples/{demo-app,nextjs,node-express,python-flask,spring-boot}/Dockerfile` all ran their final stage as uid 0 — five open Semgrep `missing-user` findings, and a bad pattern to copy from a security product's own examples. Each final stage now switches to an unprivileged account: `USER node` on the two Node images (the official image already ships it, uid 1000), a created `app` account on the Alpine (`addgroup -S`/`adduser -S`) and Debian-slim (`useradd --system --uid 10001`) bases. None of the five needed root: every app writes no files and listens on an unprivileged port (3000, or 5000 for Flask). The Next.js image additionally copies its tree with `--chown=node:node`, since the standalone server creates `.next/cache` at runtime and cannot on a root-owned tree. All five images were rebuilt and started, and answer `/health` as non-root. `TestExampleDockerfiles_FinalStageDropsRoot` is the regression guard: a missing `USER` is invisible to every other check, because the image builds green and the app serves correctly, just as root. The repo-root `Dockerfile` and `Dockerfile.goreleaser` are out of scope and tracked separately. Separately, `trivy fs` in `security.yml` is called with `--skip-dirs examples`, so example dependencies had never been scanned (found in #1645). A second, non-blocking `trivy fs examples` step now scans them and uploads its SARIF under the `trivy-fs-examples` category. Non-blocking on purpose: the examples' dependencies ship to nobody, so a CVE in Flask or a Next.js transitive should not block every unrelated PR. It reports no HIGH or CRITICAL finding today.

## [v0.24.5] - 2026-12-19

### Changed

- **chore(deps): batch 2026-12-19 (`jaegertracing/jaeger` 2.6.0 -> 2.20.0; `otel-collector-contrib` held).** The two images on the hand-audited list in `image_pins_test.go` (only in the generated stack, invisible to Dependabot) had not been audited since they were added and were about 18 months behind. Jaeger 2.6.0 runs on Alpine 3.21, which is end of life. The latest release, 2.23.0, was rejected: 2.21 removed `GET /api/services`, `GET /api/services/{service}/operations` and the `GET /api/traces` search endpoint (jaegertracing/jaeger#9260), which the Jaeger data source we provision in Grafana still calls for its health check, service picker and search (grafana/grafana-jaeger-datasource#87, open). 2.20.0 is the last release that keeps them; the template now says so above the pin. Changelog 2.7 to 2.20 read: the breaking changes cover Elasticsearch, Cassandra, Kafka, ClickHouse, remote storage, the removed v1 binaries and the UI's own move to `/api/v3`, none of which reaches the generated service (no `--config`, built-in all-in-one with in-memory storage, OTLP gRPC on 4317 from the collector, UI and query API on 16686). Image config checked against 2.6.0 from the registry manifests: same entrypoint `/cmd/jaeger/jaeger-linux`, same exposed ports, user 10001, still Alpine (3.24.1), so busybox `wget` and `/bin/sh` remain for the `CMD-SHELL` healthcheck. Not run locally (no Docker on the upkeep host). `otel/opentelemetry-collector-contrib` stays at 0.123.0 for now: the contrib `loki` exporter our generated collector config uses was removed in 0.131.0 (open-telemetry/opentelemetry-collector-contrib#41413), so moving it means switching the logs pipeline to Loki's native OTLP endpoint, which changes how log attributes land in Loki and needs a running stack to verify. `docs/upgrading.md` gains a Jaeger 2.20 entry.

## [v0.24.4] - 2026-12-18

### Changed

- **chore(deps): batch 2026-12-18 (`prom/prometheus` v3.16.0 -> v3.17.0).** Security release, not yet proposed by Dependabot (released 2026-12-11; the 2026-12-14 run did not pick it up). Moved at both pin sites (dev compose and generated compose template). 3.17.0 fixes an open redirect in the UI's `/graph` compatibility redirect, which is reachable on the generated stack's published Prometheus port, and rebuilds on Go 1.26.10 and `golang.org/x/net` 0.62.0 for CVE-2026-111943, CVE-2026-78661 and CVE-2026-97045. Of the `[CHANGE]` entries none reaches us: we use no Kubernetes SD, no `otlp-deltatocumulative` flag, no `info()` queries, no relabelling of `__type__`, and no alerting rules. Image config checked against v3.16.0: identical (user `nobody`, entrypoint `/bin/prometheus`, port 9090, busybox `/bin/wget` still present for the healthcheck). The generated template's flags (including `--web.console.*`) start the server cleanly, `/-/healthy` answers, and `promtool check config` from the new image accepts the generated `prometheus.yml`. `docs/upgrading.md` gains a Prometheus 3.17 entry.

## [v0.24.3] - 2026-12-16

### Changed

- **chore(deps): `smallstep/certificates` 0.30.2 -> 0.31.0 and `go.step.sm/crypto` 0.91.1 -> 0.96.0 (indirect, via Caddy), dropping `go-jose/v3`.** govulncheck reports GO-2026-6810, -6811, -6812 and -6813 in `go-jose/v3` 3.0.5 as called (JWK RSA parsing DoS and a CBC-HMAC panic, traced from `caddy.Adapter.Reload` and the rate-limit handler through smallstep's provisioner code), with no fixed v3 release; this kept the required `Go Vulnerability Check` red on every PR since 2026-12-14. The 2026-11-28 batch rejected `go.step.sm/crypto` 0.92.0 because `smallstep/certificates` 0.30.2 did not compile against its v4-based `jose` package; 0.31.0 (released 2026-12-15) does, so both move together and `go-jose/v3` leaves the module graph. govulncheck now reports no vulnerabilities. 0.31.0 also changes the default key type for CAs created by its `pki` package to P-384, but that package is not linked into our binary (Caddy's internal CA generates its own roots), so `self-signed` certificates are unchanged. `go mod tidy` carried along the coupled minor bumps (`grpc` 1.86.0, `google.golang.org/api` 0.318.0, `otelhttp` 0.72.0, `go-oidc` 3.22.0, `fxamacker/cbor` 2.10.0, smallstep `pkcs7`, `scep`, `cli-utils`). One new module path, `smallstep/android-attestation` (Apache-2.0).
- **chore(deps): batch 2026-12-14 (supersedes #1630, #1631, #1632, #1633, #1634, #1635, #1636).** `grafana/grafana` 13.3.2 -> 13.4.0 at both pin sites (dev compose and generated compose template; Dependabot's PR touched only the first): fixes CVE-2026-88965. The one breaking change, dropping the deprecated `alertId` annotations query parameter, does not reach the generated stack (we provision a dashboard and datasources, never query annotations by alert); the Jaeger *exporter* deprecation is Grafana's own tracing, not our Jaeger datasource. Image config checked against 13.3.2: identical (user 472, `/run.sh`, same provisioning paths). `curlimages/curl` 8.23.0 -> 8.24.0 at both pin sites: still `curl_user` uid 100 with `/bin/sh` and an executable `/entrypoint.sh`, which `seed-users.sh` depends on (#1346); the image is now built on Alpine 3.25. `alpine` 3.24 -> 3.25 in the sidecar `Dockerfile`, `Dockerfile.goreleaser`, `examples/demo-app/Dockerfile` and `test/egress`: the runtime `apk upgrade && apk add ca-certificates wget libcrypto3>=3.5.7-r0 libssl3>=3.5.7-r0` step was run against `alpine:3.25` and resolves (OpenSSL 3.5.10, busybox 1.38.0, musl 1.2.6); the stale "alpine:3.23" wording in the two Dockerfile comments now refers to the base tag generically. Test-only: `moby/moby/api` 1.57.0 -> 1.57.1, documentation and missing `Service.UpdateStatus` rollback states, nothing touching the `container`/`mount` types we use. Examples only: `next` 16.5.0 -> 16.5.1 in `examples/nextjs` (backport release, no advisories). No new module paths, licenses unchanged. `docs/upgrading.md` gains a Grafana 13.4 entry.

## [v0.24.2] - 2026-12-10

### Changed

- **chore(deps): batch 2026-12-09 (Go 1.27.5, `golang.org/x/net` 0.65.0, `golang.org/x/term` 0.49.0).** Security release, not yet proposed by Dependabot (Go 1.27.5 and `x/net` 0.64.0 shipped 2026-12-08). Go 1.27.4 -> 1.27.5 at every pin site (`go.mod` toolchain, `Dockerfile` builder `golang:1.27.5-alpine`, the three `go-version` lines in `ci.yml`, `release.yml` and `release-dryrun.yml`): security fixes to `encoding/json`, `mime`, `mime/multipart` and `net/http`, all on the sidecar's request path (`mime.ParseMediaType` backs `waf.body_scan`, ADR-116), plus bug fixes to `crypto/tls`, `net/http` and the runtime. The builder image was checked to exist on Docker Hub before the bump. `x/net` 0.63.0 -> 0.64.0 fixes CVE-2026-97047 (O(N^2) trailer deduplication in the `x/net/http2` server) and bounds Punycode work in `idna`; the `quic` stream-retire fix does not reach us. It raises `x/crypto` 0.59.0 -> 0.60.0 (indirect): `nacl/box` now rejects low-order public keys, `ssh` no longer re-checks an accepted host key on re-key and gains ML-DSA algorithms (we use neither package directly). `x/net` 0.65.0 and `x/term` 0.49.0 followed on 2026-12-10 as the monthly `golang.org/x` sync: no code change in either, they only raise `x/crypto` to 0.61.0 (also dependency-only), `x/sys` to 0.51.0 (Linux `unix` fixes: `SetMemPolicy` maxnode, abstract socket path length) and `x/text` to 0.45.0, which fixes an infinite loop in `idna` `CheckJoiners`; `x/text` reaches the binary through `santhosh-tekuri/jsonschema` (`x/text/language`), not through `idna`. No API change touches our code, no new module paths, licenses unchanged (BSD-3-Clause).

## [v0.24.1] - 2026-12-08

### Changed

- **chore(deps): batch 2026-12-07 (supersedes #1622, #1623, #1624, #1625).** OpenTelemetry Go 1.47.0 -> 1.48.0 (exporters `otlploghttp` 0.24.0, `prometheus` 0.70.0) with `contrib/bridges/otelslog` 0.21.0 -> 0.21.1. 1.48 moves `otel/log/global` to a deprecated compatibility module; we never import it, so no code change. New module paths, all approved licenses: `cenkalti/backoff/v7` (MIT, `otlploghttp` retry), `go.opentelemetry.io/proto/slim/otlp` (Apache-2.0, `otlploghttp`), `pandatix/go-abnf` (MIT, via `prometheus/common` 0.74). `grafana/loki` 3.7.10 -> 3.7.11 at both pin sites (dev compose and generated compose template; Dependabot's PR touched only the first): bug fixes and a containerd security bump, image config unchanged (user 10001, `/usr/bin/loki`). Examples only: `modernc.org/sqlite` 1.63.0 -> 1.64.0 in `examples/demo-app` (1.64.1 is in its changelog but not tagged yet) and `next` 16.4.6 -> 16.5.0 in `examples/nextjs`.

## [v0.24.0] - 2026-12-03

### Added

- **feat(#1515): `vibewarden serve` warns at boot about unknown keys in `vibewarden.yaml`.** The runtime loader stays lenient about unrecognised keys for forward-compat (ADR-065), which meant a typo was dropped in silence — `body_size.max_bytes` instead of `body_size.max` left the body-size limit at its default with nothing in the logs to say so. For a security product a config typo must not silently disable a protection. Serve now runs the same schema scan `vibew validate` and `vibew bundle` use (`config.LoadStrict`, ADR-082) against the file it actually loaded and logs one `WARN` naming the file and every offending dotted key. It is a warning, not a failure: boot behaviour, including forward-compat with configs written for a newer sidecar, is unchanged, and `vibew validate` remains the strict gate. The scan is driven by the new exported `config.UnknownKeys` and `config.WarnUnknownKeys`, sharing the walker with the strict loader so the two cannot drift; `config.Config` gained a `SourceFile` field recording the absolute path viper resolved, kept out of all serialised config output.
- **feat(generate): `--rotate-credentials` on `vibew generate` and `vibew dev` (#1538).** The explicit opt-in out of the new reuse behaviour: it replaces all five values in `.vibewarden/generated/.credentials`. Rotation is a one-shot step that runs before generation, never a flag read inside it — `vibew dev --watch` regenerates on every config save, so a rotation flag living in the generate path would rotate once per save and reproduce the very bug this fixes. New port `ports.CredentialRotator`, implemented by the generate application service.

  On a project with `auth.mode: kratos`, rotating alone cannot produce a startable stack — the `kratos-db` volume keeps the password it was initialised with — so the rotation and the volume removal have to happen in one run:

  ```
  vibew dev --rebuild --volumes --rotate-credentials
  ```

  That is the documented one-command path (it destroys local auth data: users, sessions). A bare `vibew dev --rotate-credentials` on such a project is now refused before any Docker call, with that command named in the error, instead of rotating and then stalling in `kratos-migrate` with `password authentication failed for user "kratos"`. Without a vibew-managed `kratos-db` it rotates and starts normally. `vibew generate --rotate-credentials` only rewrites files, so it still points at `vibew down -v --yes` before the next start.

### Changed

- **chore(deps): `testcontainers-go` and its `postgres`/`redis` modules 0.44.0 -> 0.45.0 (supersedes #1589).** Test-only. The release's breaking changes move client adapters for the CockroachDB, Dex and Cosmos DB modules into separate `examples` modules; we use only `postgres` and `redis`, whose `Run` APIs are unchanged. `GenericContainer` and `WithWaitStrategy`, which our integration tests call, are not deprecated. Pulls `moby/moby/client` 0.6.2, `docker/go-connections` 0.8.2, `moby/go-archive` 0.3.3, `magiconair/properties` 1.18.12 and a newer `Azure/go-ansiterm`, all test-only. `moby/go-archive` 0.3.3 adds two new module paths, `github.com/moby/sys/mount` and `github.com/moby/sys/mountinfo`, both test-only and Apache-2.0 (approved license). `pgregory.net/rapid` drops out of the graph. Verified with `go vet -tags integration` on every package that uses testcontainers; the integration run itself is CI's.
- **chore(deps): `moby/moby/api` 1.56.1 -> 1.57.0 and `golang.org/x/term` 0.47.0 -> 0.48.0.** `moby/api` is test-only (`container.HostConfig` and `mount.Mount` in `test/integration/multisite_test.go`); 1.57.0 moves the Engine API spec to OpenAPI 3.2 and adds a `restarting` attribute to `die` events, neither touching those types. `x/term` 0.48.0 only raises its `x/sys` floor to 0.50.0. No new module paths.
- **chore(deps): `github.com/redis/go-redis/v9` 9.23.0 -> 9.24.1.** Used only by the Redis rate-limit store (`internal/adapters/ratelimit`). Of the 9.24.0 behaviour changes, one reaches us: `Script.Load` no longer takes the digest from the server's `SCRIPT LOAD` reply, so the token-bucket script run through `NewScript(...).Run` keeps its client-computed SHA-1 and a misbehaving server cannot redirect later `EVALSHA` calls. The rest (full-duplex spare connections, async OTel pool instruments, cluster metadata routing, client-side caching, MultiDB) is opt-in or covers features we do not use. 9.24.1 stops the RESP reader allocating a bulk reply's announced length up front above 32 MiB, so a hostile server or proxy can no longer force a large allocation in the sidecar before sending data. `ScanIterator.Vals` changed too; we never scan. Drop-in, BSD-2-Clause as before, no other module moves.

### Fixed

- **fix(#1520): `waf.mode: block` is usable on binary upload endpoints — new opt-in `waf.body_scan` skips body scanning by media type or by path (ADR-116).** The WAF scanned the first 8 KB of every request body against every enabled rule category regardless of `Content-Type`, and raw binary bytes routinely match the command-injection patterns — a pair of backticks is enough to fire `cmdi-backtick` — so block mode rejected legitimate zip and octet-stream uploads with `403 waf_blocked`. The existing `waf.exempt_paths` was the only escape hatch and it is too coarse: it bypasses the whole request, query parameters and headers included. `waf.body_scan.skip_media_types` (patterns such as `application/zip`, `application/octet-stream` or `image/*`, matched after `mime.ParseMediaType` strips `; charset=…`/`; boundary=…`) and `waf.body_scan.skip_paths[].path` + optional `media_types` (a `path.Match` glob, `media_types` omitted meaning any media type on that path — the way to cover a `multipart/form-data` endpoint, since parts are not inspected individually) skip **body** inspection only. Query parameters and the `Cookie`, `Referer` and `User-Agent` headers are still scanned for every enabled category on the same request, so the exclusion is strictly narrower than `exempt_paths`. On a skip the body is left completely untouched — not read, not buffered, not re-wrapped — so the upstream and the body-size handler receive the original `io.ReadCloser` byte for byte.

  Both lists default to `[]`: a security product must not quietly narrow a protection on upgrade, so the recommended binary media types are documented rather than enabled. `vibew validate` and `vibew bundle` now run a new `validateWAF` check that rejects an invalid media-type pattern, an empty or non-glob `path`, and the catch-all `*`/`*/*` (indistinguishable from turning scanning off, which is what `waf.enabled: false` and `exempt_paths` are for) — naming the offending key rather than silently no-opping. Validation and the request path share one definition of valid: both go through the new `waf.BodyScanPolicy` value object. `vibew serve` validates too (`config.Load` runs `Config.Validate`), so a bad pattern in `vibewarden.yaml` stops the sidecar rather than being ignored; the fail-closed fallback in the middleware — error log, every body scanned, `Provision` still succeeds — covers only handler JSON given to Caddy directly, such as hand-edited `vibew eject` output. Exempting a text-bearing media type logs one startup warning. Accepted and documented trade-off: a client may declare an exempted `Content-Type` and put a text payload in the body — `skip_paths` confines that to the upload endpoint. `vibew eject` and multi-site inherit the feature through the same handler JSON, whose new `body_scan` object decodes to the skip-nothing zero value for configs that omit it.

- **fix(#1519): single-site `vibew serve` keeps watching `vibewarden.yaml` after the file is replaced, so hot reload actually fires.** The watcher, the `ports.ConfigWatcher` adapter and the reload service were all wired up on the single-site path already — `watch.enabled` defaults to `true` — but the fsnotify watch was placed on the config file itself, and fsnotify watches an *inode*. Practically every writer of `vibewarden.yaml` replaces it rather than editing it in place (editors with atomic save, `vibew add`, `mv`, host-side tooling), which left the watch bound to the discarded inode: no reload for the change that replaced it, and none for any edit after it. Combined with `docker compose up -d` not recreating a container when only a bind-mounted file changed, a stale config ran silently until someone restarted by hand — which is why this read as "single-site serve does not watch at all". The adapter now watches the containing directory *and* the file, filtering directory events by name: the directory watch catches the rename-into-place (and the remove-then-recreate variant) and re-arms the file watch on the new inode, while the file watch is what still catches writes to a single-file bind mount such as the `./vibewarden.yaml:/etc/vibewarden/vibewarden.yaml` mount in the generated `docker-compose.yml`, where the directory belongs to the container and never sees the host's write. `Remove` and `Rename` of the target are deliberately not treated as changes — the file is absent at that instant and the reload would only fail; the `Create` that completes the replacement is what triggers it. Writes to sibling files in the same directory (editor swap files, `docker-compose.yml`, the bundle) do not trigger a reload. Regression tests cover both replacement shapes, a follow-up edit after the replacement, and sibling-write quiet. Serve also logs one `INFO` at boot naming the file it is watching and the debounce in force, so an operator can confirm the feature is live instead of inferring it from a reload that never comes.
- **fix(#1519): `vibew dev --watch` keeps watching `vibewarden.yaml` after the file is replaced too.** The dev command wired a second, near-duplicate `ports.ConfigWatcher` implementation (`internal/adapters/ops.FsnotifyWatcher`) that watched the file inode only and so carried the same bug — and reproducibly so, because `vibew add` itself replaces `vibewarden.yaml` via `os.Rename`: one `vibew add auth` in another terminal left the running watch loop permanently deaf, with no regenerate and no restart for that change or any later edit. `vibew dev --watch` now uses the same repaired adapter as `vibew serve` and the duplicate is deleted, so there is exactly one `ConfigWatcher` implementation in the binary (asserted at compile time) and the atomic-replace requirement in the port's contract holds for every watch rather than for one of two call sites. Watcher diagnostics go to stderr at `WARN`, or at `DEBUG` under `vibew dev --verbose`.
- **fix(#1537): `vibew add <feature>` no longer reformats the whole `vibewarden.yaml`.** The node-based upsert promised by CLAUDE.md held for comments but not for layout: `yaml.v3`'s encoder defaults to 4-space indentation, so every `vibew add auth` rewrote all of the 2-space config vibew itself had written; the parser records no blank lines, so the section separators collapsed into one dense block; and the toggler rebuilt a fresh document node around the root mapping, which dropped the trailing commented-out "Escape hatches" stanza `vibew init` emits (yaml.v3 attaches it to the *document*, not the mapping). All three write paths now encode at the indentation the file itself uses — read off the source bytes, 2 spaces for a file with no nesting to measure, so a hand-written 4-space config is not reindented either — carry the parsed document node through, and restore the original blank lines from the source bytes before writing. The only lines a `vibew add` run touches are the ones it meant to. A newly appended section gets one blank line of separation, and the content of a block scalar (where a whitespace-only line is significant) is left byte-exact. The acceptance test round-trips the real `vibew init` output through `vibew add auth` and fails on any inserted or missing line outside the new `kratos:`/`auth:` block, with a second case over a 4-space config.
- **fix(#1537): `vibew init --name <name>` echoes the name it actually wrote.** `vibew init --name smokeapp` in a directory called `app` printed `Project "app" created!` while writing `name: "smokeapp"` to `vibewarden.yaml`. The success message and the `vibew prompt-template --name ...` hint now use the effective name — `--name` when given, the directory name otherwise — so the output agrees with the file.
- **fix(#1537): `vibew add auth --help` points at `vibew dev`.** The next-steps list still said `docker compose up kratos`, a command against a compose file the user does not own (it is regenerated under `.vibewarden/generated/` on every run). A test now fails on any `vibew add <feature>` help text that tells the user to run `docker compose up`.
- **fix(#1537): `GET /_vibewarden/admin/users` reports `"total": 0` for an empty list instead of `-1`.** Kratos' list endpoint returns no total count, so the adapter reported the documented "unknown" sentinel unconditionally — including when the answer was plainly zero. A page that comes back short but not empty is the last page, which makes the count exact: the adapter now derives `(page-1) * per_page + len(page)` in that case, and reports `0` for an empty page 1. It keeps `-1` where the total is genuinely unknown — a full page, which may have more identities beyond it, and an empty page after the first, which may simply be a request past the end (`page=50&per_page=20` must not report 980 users on a three-user install). `docs/openapi.yaml` records the narrowed contract.
- **docs(#1537): `overrides.*` paths are documented as project-root-relative, matching the code.** The config files `vibew init` and `vibew wrap` emit claimed the paths were relative to `.vibewarden/generated/`, while `internal/app/generate` reads them relative to the working directory — so a user following the comment pointed at a file that is not there. The docs were aligned with the code (the behaviour is unchanged and is what users would expect when running `vibew` from the project root): both config templates, `vibewarden.reference.yaml`, `docs/configuration.md`, `schema/v1/config.json` and `llms-full.txt` now all say project root. A behavioural test resolves a relative `overrides.compose_file` against a decoy of the same name inside the output directory, and a grep guard stops the old claim from returning.
- **fix(#1582): `vibew eject` now carries `server.*` timeouts, `max_connections` and `max_header_bytes` into the generated Caddy config.** The eject use case built its `ports.ProxyConfig` without `ServerTimeouts`, `MaxConnections` or `MaxHeaderBytes`, so an ejected standalone config silently fell back to Caddy's own defaults — read and write timeouts off, 5m idle, no connection cap, 16 KiB headers — no matter what `server:` said in `vibewarden.yaml`. A config hardened for `vibew serve` therefore lost that hardening the moment it was ejected. The timeout mapping (including the documented defaults and the `0`-means-off rule) moved out of the serve wiring into the new shared `internal/app/proxycfg` package, so `vibew serve` and `vibew eject` now translate one `server:` block the same way by construction. A new test asserts the emitted JSON artifact, not the intermediate config: `read_timeout`, `write_timeout`, `idle_timeout`, `read_header_timeout`, `read_idle_timeout`, `write_idle_timeout`, `max_header_bytes` and the `vibewarden_conn_limit` listener wrapper. Found by the reviewer agent on #1574.
- **fix(#1549): the built-in login and registration pages no longer report "Could not start login session" to a user who is already logged in.** Kratos refuses to mint a login or registration flow for a browser that already carries a valid session — `400` with `{"error":{"id":"session_already_available"}}`, a body that has no `ui` section and no `?flow=` redirect to recover from — so the init helper threw and the pages showed their generic banner. Retrying never cleared it, which read as an outage to a user who in fact had a session. `startFreshFlow()` now recognises that error id and rethrows it as its own signal, and every caller (page load, password submit, OIDC submit) sends the user on to the validated `return_to`, falling back to `/`; an off-origin `return_to` still falls back to `/` via the existing `safeReturnTo` check. A submit rejected with `session_already_available` — the session appeared in another tab while the page sat open — navigates instead of being reported as bad credentials or a failed signup, and is deliberately not treated as a stale flow, so it does not trigger the `410`/CSRF retry. Genuine init failures keep their banner. Covered by ten new cases in the `make check-authui-js` suite, with the fake Kratos extended to model an active session on both the init and submit endpoints; eight of them fail against the pre-fix templates.
- **ci: Build & Test job timeout raised from 10 to 20 minutes.** The job takes about 9 minutes on hosted runners, most of it in `go test -race ./...` (#1313), so the 10-minute cap cancelled Build & Test on main and on PRs and blocked merges. CI only; no change to the binary.
- **fix(generate): credentials are generated once per project instead of on every run, so a second `vibew dev` no longer breaks the Kratos database (#1538).** ADR-009 requirement 2 made every `vibew dev`, `vibew generate` and `vibew obs up` write fresh random credentials, but the `kratos-db` volume survives across runs and Postgres only honours `POSTGRES_PASSWORD` when it initialises an empty volume. Any second run after the first successful boot left `kratos-migrate` with `password authentication failed for user "kratos"`, stalled `vibew dev` for minutes on the `service_completed_successfully` dependency, and the only recovery (`vibew down -v --yes`) destroyed every local identity and session — so any config edit cost the developer their auth data. `Generate` now reads `.credentials` first, reuses every populated field and generates only missing or empty ones (field by field, so a truncated or hand-edited file self-heals without a full rotation); an unreadable `.credentials` fails loudly rather than silently rotating. ADR-115 supersedes ADR-009 requirement 2 only; requirements 1, 3, 4 and 5 are unchanged and guarded by tests. `vibew obs up` is fixed by the same change — it rotated credentials on a *running* stack. `vibew bundle` drives the same generator, so re-bundling into an output directory that already holds `.credentials` now keeps those values instead of rotating per bundle: a remote host that preserved its Postgres volume across deploys keeps authenticating. The flip side is that two bundles taken from one output directory carry the same secrets, so `vibew bundle --overwrite` — which already replaces the preserved `.env` — now rotates the credentials behind it, and a fresh `--output` directory still produces an independent set.
- **fix(down): `vibew down -v` deletes `.credentials` and `.env` with the volumes (#1538).** The credential files describe the volumes being destroyed, so they are now destroyed together and the next run starts from one consistent state; `vibew dev --rebuild --volumes` behaves identically. The confirmation prompt and the summary line name the files. Nothing is deleted on the no-compose-file path, so `vibew down -v` in an unrelated directory still touches nothing, and a missing file is not an error. After this, `vibew secret get` finds nothing until the next `vibew dev` or `vibew generate`.

  **Upgrade note:** a project already in the broken state (its `kratos-db` volume holds a password from a run before this release) is **not** auto-healed — `.credentials` is reused as-is, which is still the wrong password for that volume. Run `vibew down -v --yes` once after upgrading; from then on repeated `vibew dev` keeps your local users and sessions. The `vibew doctor` "Kratos DB credentials" check and the `vibew dev` diagnostic from #1436 stay in place as the safety net for the rotation case.

### Security

- **chore(security): risk-accept CVE-2026-116587 in `go-jose/v3` 3.0.5 via `.trivyignore`.** JWK RSA parsing DoS (GHSA-mgcc-cww5-fp2q) with no fixed upstream release. v3 is transitive only (Caddy, `smallstep/certificates`, `go.step.sm/crypto`); VibeWarden never configures Caddy's `acme_server` or step provisioners, so no client-supplied JWK reaches it, and our own JWT code uses the patched `go-jose/v4`. `go.step.sm/crypto` 0.92.x would drop v3 but breaks `smallstep/certificates` 0.30.2, still the latest. Without this the required Trivy check blocks every PR and main. Tracked for removal in #1612.

- **chore(deps): Go toolchain 1.27.3 -> 1.27.4.** Released 2026-11-10. GO-2026-6859 (CVE-2026-97054) is reachable: when an HTTP/1 request exceeds a `MaxBytesReader` limit, net/http sets `Connection: close` without synchronization, so a handler that reads the body while another goroutine writes response headers can crash the process. Our body-size handler (`internal/adapters/caddy/bodysize_handler.go`) wraps proxied request bodies in `http.MaxBytesReader`, and the reverse proxy streams that body upstream while copying response headers back, which is that pattern: an oversized upload could take the sidecar down. The other eleven advisories (GO-2026-6848 to GO-2026-6858) are cgo flag and linker injection in `cmd/go`, `cmd/compile` and `cmd/link`; we build with `CGO_ENABLED=0` from our own sources, so they are not reachable but are cleared anyway. Moved at every pin site: `toolchain` in `go.mod`, `golang:1.27.4-alpine` in the `Dockerfile` builder stage, and `go-version` in `ci.yml`, `release.yml` and `release-dryrun.yml`. The `go` directive stays at 1.27. `golangci-lint` v2.15.0 reads 1.27.4 export data (0 issues).

- **chore(deps): `golang.org/x/net` 0.61.0 -> 0.62.0.** Released 2026-10-27, the day after the weekly Dependabot run, with fixes for two `x/net/html` advisories: GO-2026-6866 (CVE-2026-97045, `Render` could emit raw text that re-parses in a different foreign namespace) and GO-2026-6860 (CVE-2026-78661, quadratic allocation in `Parse` on many short text runs). Neither is reachable: VibeWarden imports only `x/net/publicsuffix` itself, and `x/net/html` arrives through Caddy and smallstep, where govulncheck reports both as imported but never called. Bumped to clear them from the binary. The rest of the release is bounds-check and nil-parse panic fixes in `ipv4`/`ipv6` and per-path connection IDs in `quic`. It requires the `x/crypto`, `x/sys`, `x/term` and `x/text` versions already pinned, so no other module moves and no new licenses. Still open and unfixed upstream: GO-2026-5932 in `x/crypto` (no fixed version), also imported but not called.
- **chore(deps): `golang.org/x/net` 0.62.0 -> 0.63.0 (supersedes #1604).** One code change, an `http2` hook that only the next net/http uses, plus `x/crypto` 0.59.0, `x/text` 0.44.0 and `x/sync` 0.25.0. `x/crypto` 0.59.0 tightens `ssh` certificate checks and removes DSA; VibeWarden imports no `x/crypto` package directly. `x/text` 0.44.0 bounds Punycode and `ParseAcceptLanguage` work. No new module paths.
- **chore(deps): `github.com/jackc/pgx/v5` 5.11.0 -> 5.12.0** (pulls `jackc/puddle/v2` 2.2.2 -> 2.2.3). Released 2026-10-30 with two high-severity fixes. GHSA-95fj-3fxw-g62g: in 5.9.0 through 5.11.0, `require_auth` and `channel_binding=require` could be bypassed by an impersonating server when TLS identity was not verified. This one is reachable, because the audit adapter opens `database.url` verbatim through the `pgx` stdlib driver, so a user DSN that relies on `require_auth` without `sslmode=verify-full` was exposed. GHSA-j38q-h3ph-jjpq (SQL injection in simple-protocol `SendBatch`) is not: VibeWarden never batches. The release's one breaking change, a new `Tx` method on `BatchResults`, does not apply since nothing here implements that interface. No new licenses.
- **chore(deps): `github.com/jackc/pgx/v5` 5.12.0 -> 5.13.0.** Released 2026-11-11. GHSA-w9rp-vfrh-q8vv: a malformed server response with fewer row values than fields panicked in `Rows.Values`; we never call `Rows.Values` (the audit adapter scans through `database/sql`), so it is not reachable here. The fix that does reach us: a connection closed while a response is being read is no longer reported as safe to retry, so `database/sql` no longer silently re-runs an audit `INSERT` that may already have executed. The one listed behaviour change (file-backed `sslcert`/`sslkey` reloaded per handshake instead of stored in `TLSConfig.Certificates`) only matters to code that copies or replaces `pgconn` `TLSConfig`; we pass `database.url` to the driver unchanged, and DSNs with client certificates now pick up rotated files without a restart. Pulls `x/sys` 0.50.0. No new module paths.
- **chore(deps): `github.com/go-jose/go-jose/v4` 4.1.6 -> 4.1.7.** Released 2026-10-30 with five advisories fixed: a panic in `Thumbprint` on an RSA key with `e=0` (GHSA-r39w-98wm-9pp6), a JSON panic on embedded unexported claim fields (GHSA-27pc-rm86-68pq), an unprotected header overriding an empty protected one (GHSA-p9j4-2j95-j4rv), unbounded RSA size in certificate verify (GHSA-v6h2-qj3f-2h6v), and quadratic work on JWS/JWE JSON with many signatures or recipients (GHSA-c67m-wr4h-2ccg, now capped at 32). `internal/adapters/jwt` verifies inbound tokens with `jwt.ParseSigned`, which accepts compact serialization only, so the JSON-serialization caps do not change behaviour for us. The release deprecates `jose.ParseSigned` and `jose.ParseEncrypted` in favour of the `...Compact` and `...JSON` variants; we call neither (only `jwt.ParseSigned`, which is not deprecated, and staticcheck reports nothing). Not fixed by this bump: the `go-jose/v3` copy that Caddy and smallstep pull in (see the Trivy note on PR #1584).
- **chore(deps): `grafana/grafana` 13.2.4 -> 13.3.2 (supersedes #1587, #1600).** Ten CVE fixes in 13.3.0, six more in 13.3.1 (security-only patch, no config changes), two in 13.3.2 (CVE-2026-107561 and CVE-2026-88960, plus a folder-provisioning fix; its Dockerfile changes are base-image patches only). Dependabot again bumped only the dev `docker-compose.yml`, so #1587 failed `TestTemplateImagePins_MatchDevCompose`; both pin sites move together here. The release's one listed breaking change renames the `[marketplace]` ini section to `[plugins_marketplace]`, which we do not set; the removed `isDefault` is a frontend plugin type, not the provisioning key `grafana-datasources.yml.tmpl` uses. The change that could bite us is "remove bash from the alpine image": checked against the v13.3.0 Dockerfile and the published image config that `/run.sh` is now `#!/bin/sh`, the entrypoint is still `/run.sh` with `User: 472`, the default stage is still alpine (busybox `sh` and `wget` stay, so both compose healthchecks run unchanged), and Prometheus, Loki and Jaeger still ship under `data/plugins-bundled`. Not verified: a live `observability` profile start (no Docker on the upkeep host). Grafana migrates the `grafana-data` volume forward, so going back to 13.2 needs a fresh volume; `docs/upgrading.md` says so.
- **chore(deps): `go-jose/v4` 4.1.7 -> 4.1.9 and `klauspost/compress` 1.20.1 -> 1.20.2 (supersedes #1592).** GO-2026-6865 in `klauspost/compress` (zstd/huff0) is reported as called by govulncheck (traced through Caddy's `encode` handler zstd writer) and failed every Go PR since 2026-11-09; 1.20.2 fixes it. go-jose 4.1.8 adds ML-DSA; 4.1.9 restores `OpaqueSigner` for unknown key types and returns `ErrUnsupportedKeyType` for unsupported curves and oversized RSA moduli, neither of which changes `jwt.ParseSigned` for valid tokens. Rejected: `go.step.sm/crypto` 0.92.0, which would have dropped `go-jose/v3` by moving its `jose` package to v4, but changes `jose.Expected` and the JWT builder API so `smallstep/certificates` 0.30.2 (latest, pulled in by Caddy's `caddypki`) no longer compiles. Stays on 0.91.1. Still open: CVE-2026-116587 in `go-jose/v3` 3.0.5 (no fixed release) keeps the required Trivy scan red; see PR #1584. No new module paths, so no new licenses.
- **chore(deps): embedded Caddy 2.11.7 -> 2.11.9 (supersedes #1590).** 2.11.8 is a security and hardening release (GHSA-r766-rf9f-588h host path escape, GHSA-f278-mgc7-46j3 FastCGI script selection, GHSA-25cw-38mq-q7m6 file matcher bypass, hop-by-hop headers stripped from 1xx completing CVE-2026-55458, query log filter redaction after `#`); 2.11.9 fixes its PHP directory-index regression and more FastCGI issues. Breaking changes checked against the Caddy JSON VibeWarden builds: it emits no `request_body` `max_size`, TLS `curves`/`protocol_min`, `expression` matchers, `handle_errors`, `file_server` or `try_files`, so the stricter validation cannot reject our config. Two changes reach users: requests with an invalid or dots-only `Host` now get `400` before any route runs, and with `compression.enabled` the `encode` handler now compresses even when the request sends `Cache-Control: no-transform` (a response `no-transform` is still honoured) and always sets `Vary: Accept-Encoding`. Also relevant: idle-timeout fixes for HTTP/2 uploads to slow upstreams and HTTP/1.1 uploads that time out near the end, and headers we set (HSTS and the rest) are no longer lost when an upstream sends 103 Early Hints. No new module paths.
- **chore(deps): `prom/prometheus` v3.15.1 -> v3.16.0 (supersedes #1594).** Both pin sites, which #1594 missed (it failed `TestTemplateImagePins_MatchDevCompose`). The `[CHANGE]` items (search API `batch_size` clamp, `--web.external-url` defaulting to https only with a TLS web config, subquery sample stats, removed RW2 metadata metrics) do not touch the flags or scrape config we generate. Published image config compared with 3.15.1 through the registry API: same `User: nobody`, `/bin/prometheus` entrypoint and default flags, so the compose `command:` and `wget` healthcheck run unchanged.
- **chore(deps): `grafana/loki` 3.7.9 -> 3.7.10 (supersedes #1607).** Both pin sites, which #1607 missed. Patch release: dependency updates, among them `x/net` 0.62.0 and `x/crypto` 0.59.0 marked security, and an opt-in TLS curve setting. `cmd/loki/Dockerfile` is identical and `loki-config.yml.tmpl` is untouched.
- **chore(deps): `spring-boot-starter-parent` 4.1.2 -> 4.2.0 in `examples/spring-boot` (supersedes #1606).** `spring-boot-starter-web`, deprecated in favour of `spring-boot-starter-webmvc`, is still published, but the example moves to the replacement. None of the properties deprecated or renamed in 4.2 are set. `mvn package` passes on Java 25. Example only.
- **chore(deps): `next` 16.4.2 -> 16.4.6 in `examples/nextjs` (supersedes #1586, #1593, #1599).** 16.4.3, 16.4.4 and 16.4.6 are LTS backports; 16.4.5 fixes seven moderate advisories, mostly `use cache` cross-tenant leaks and an Edge runtime HttpOnly cookie exposure. Example only, not shipped in the binary.
- **chore(deps): `modernc.org/sqlite` 1.61.0 -> 1.63.0 in `examples/demo-app` (supersedes #1588, #1595).** 1.61.1 fixes prepared statements being re-planned on every execution since 1.61.0 and two VFS panics; 1.62.0 adds opt-in `fdatasync` and illumos, SQLite stays 3.54.1. `modernc.org/libc` moves to v1.80.1 with it, as the driver requires. Then 1.62.0 -> 1.63.0 (released 2026-11-22): connections open with `SQLITE_OPEN_NOMUTEX`, which only matters to code that reaches the raw SQLite handle (the demo does not), and a zero-length BLOB now scans as an empty `[]byte` instead of nil (the demo stores no BLOBs). `libc` stays v1.80.1. Demo only.
- **chore(deps): `python` 3.14-slim -> 3.15-slim in `examples/python-flask` (supersedes #1601).** Flask 3.1.3's only compiled dependency, MarkupSafe 3.0.4, ships cp315 manylinux wheels, so the compiler-less slim image still installs. Not built locally (no Docker on the upkeep host). Example only.

## [v0.23.0] - 2026-10-27

### Added

- **feat(server): `server.read_header_timeout`, `read_idle_timeout`, `write_idle_timeout` and `max_header_bytes` (#1573).** Caddy 2.11.6+ caps the request header block at 16 KiB and cuts a transfer that makes no progress for a minute, in either direction. Both were fixed values in v0.22.2; they are now keys under `server:` with Caddy's defaults, so an app with large cookies or clients on flaky links can raise them, and `"0"` turns a timeout off. Checked against the embedded Caddy in `internal/adapters/caddy` integration tests: a 24 KiB header gets 431 by default and 200 with `max_header_bytes: 65536`, and a stalled upload is cut after `read_idle_timeout` instead of a minute.

### Fixed

- **fix(server): `idle_timeout: "0"` now disables the keep-alive timeout (#1573).** The key was omitted from the Caddy JSON, so Caddy applied its own 5-minute default. An explicit `"0"` (or any zero duration such as `"0s"`) is now emitted as a negative duration, which Caddy treats as off; the same applies to the three new timeouts. The `read_timeout`, `write_timeout` and `idle_timeout` docs also no longer claim that an empty value disables the timeout: it takes the default.
- **fix(waf): a request whose body stalls past the read deadline gets `408 Request Timeout` (#1573)** instead of an error-level `waf middleware: scanning request ... i/o timeout` log line and a pass-through to the upstream with a dead body. Other body read errors still fail open.

### Changed

- **docs: a streaming response is also bounded by `server.write_timeout` (60 s), not only `resilience.timeout`.** `docs/websockets.md` now lists both, plus `write_idle_timeout` and why a quiet stream is safe from it. The upgrade notes describe all three Caddy 2.11.7 limits, including the HTTP/2 behaviour of the header cap (a protocol error, not a 431). `server.read_timeout`, `write_timeout` and `idle_timeout` were missing from `vibewarden.reference.yaml`, `docs/configuration.md` and `llms-full.txt` and are now documented there.

## [v0.22.4] - 2026-10-26

### Security

- **chore(deps): batch the Dependabot PRs of 2026-10-26 (supersedes #1576, #1577, #1578, #1579).** All four Dependabot PRs bumped only the dev `docker-compose.yml`, not `internal/config/templates/docker-compose.yml.tmpl`, so each would have failed `TestTemplateImagePins_MatchDevCompose` on its own; both pin sites move together here.
  - **`prom/prometheus` v3.15.0 -> v3.15.1.** Security-only release: built with Go 1.27.3 and `x/net` 0.60.0 (the same HTTP/2 advisories GO-2026-6611, -6612, -6617 the v0.22.1 batch fixed in our own binary) and CA bundle updated to distrust the compromised eMudhra and Comodo AAA roots.
  - **`grafana/loki` 3.7.8 -> 3.7.9.** Patch release: Go 1.26.10, containerd and OTel security bumps, request-body limits on the ruler and LogQL analyzer APIs, and a fix for concurrent WAL `Append()` corrupting the ingester WAL. No config change; `loki-config.yml.tmpl` is untouched.
  - **`grafana/grafana` 13.0.11 -> 13.2.4.** The 13.1 and 13.2 lines deferred by v0.22.3 for their own review; this is that review. The breaking changes listed in the 13.1.0 and 13.2.0 notes (Azure and SigV4 auth removed from core Prometheus, Zipkin out of core, `alertingSaveStateCompressed` flag removed) do not touch anything we provision. The one structural change that does: Prometheus, Loki and Jaeger are no longer core plugins in `public/app/plugins/datasource` and now ship as catalog plugins under `data/plugins-bundled` in the full (non-slim) image. Checked against the published `linux/amd64` image through the registry API (no local Docker on the upkeep host): `data/plugins-bundled/{prometheus,loki,jaeger}/plugin.json` are present with the same plugin IDs `grafana-datasources.yml.tmpl` uses, the config still sets `User: 472` and `Entrypoint: /run.sh`, the default Dockerfile stage is still alpine (the new distroless target is opt-in), and busybox `wget` is still at `/usr/bin/wget`, so the compose healthcheck runs unchanged. Not verified: a live `observability` profile start with dashboards loading; Grafana runs forward-only DB migrations on the existing `grafana-data` volume, so going back to 13.0 needs a fresh volume.
  - **`spring-boot-starter-parent` 4.1.1 -> 4.1.2 (`examples/spring-boot`).** Bug-fix release (JWT `issuer-uri`/`jwk-set-uri` handling, graceful shutdown races); the example inherits its Java version from the parent and nothing else changes.

## [v0.22.3] - 2026-10-25

### Security

- **chore(deps): Grafana `grafana/grafana-oss:13.0.2` -> `grafana/grafana:13.0.11`, a pin Dependabot could never move.** Grafana Labs stopped publishing the `grafana-oss` repository after 13.0.2 (2026-06-02); every later release, 13.0.3 to 13.0.11 and the 13.1 and 13.2 lines, exists only under `grafana/grafana`. Dependabot saw no newer tag under the old name, so the observability stack sat four months and nine patch releases behind, missing the fixes for 15 CVEs listed in the 13.0.7 to 13.0.11 release notes. The move stays on the 13.0 patch line so this change is only the rename plus security patches; 13.1 and 13.2 are left for Dependabot to propose on the new name and get their own review. Verified on the real image: `grafana/grafana:13.0.11` reports `edition: Open Source` in `buildInfo` (the same build `grafana-oss` shipped), keeps the `/run.sh` entrypoint and uid 472, still ships `wget` so the compose healthcheck runs unchanged, and with the provisioning files rendered from `internal/config/templates/observability/` it returns `/api/health` `"database": "ok"`, loads the `vibewarden-overview` dashboard and the Prometheus, Loki and Jaeger datasources. Bumped at both pin sites (dev `docker-compose.yml` and `docker-compose.yml.tmpl`) so `TestTemplateImagePins_MatchDevCompose` stays green. Regenerating picks up the new image, which only affects projects running the `observability` profile.

- **chore(deps): `go-chi/chi/v5` 5.3.2 -> 5.5.0 (indirect, Dependabot alert #55).** 5.4.0 fixes GHSA-j6qf-3m9c-vwj3, client IP spoofing through `X-Forwarded-For` in `middleware.ClientIPFromXFF` (`RemoteAddr` is now treated as the rightmost hop). Not reachable here: chi arrives only through Caddy's `caddypki/acmeserver` router, and govulncheck reports the vulnerable symbol as required but never called; VibeWarden resolves client IPs itself. Bumped to clear the alert and to keep a spoofable IP helper out of the binary. 5.5.0 on top adds only middleware changes (`Deprecation` header, `Retry-After` rounding, `ContentCharset` parsing) that nothing here calls. One module path changed version, none added, so no new licenses (chi is MIT).

## [v0.22.2] — 2026-10-24

### Changed

- **chore(deps): OpenTelemetry Go 1.46 -> 1.47, with the logs API and SDK at their first stable release (supersedes #1566).** Deferred from the v0.22.1 batch. `go.opentelemetry.io/otel/log` and `otel/sdk/log` go from 0.22.0 to 1.47.0, so the "OTel log SDK is still maturing (v0.x)" risk recorded in ADR-015 is retired: those two modules now carry upstream's v1 stability guarantee. The OTLP log exporter (`otlploghttp` 0.23.0), the Prometheus exporter (0.69.0) and the `otelslog` bridge (0.21.0) stay on v0 lines. Release notes checked against the code: the deprecated `otel/log/global` package is not used (the `LoggerProvider` is injected into the bridge, never set globally), the removed `OTEL_GO_X_METRIC_EXPORT_BATCH_SIZE` variable is not read or emitted anywhere, and the contrib breaking changes are confined to `otelhttp` client labelers and message events, which VibeWarden does not import (it reaches `otelhttp` only indirectly through Caddy, whose module stays at its own pin). One behaviour change reaches VibeWarden: span and log record attribute values are now cut at a nesting depth of 64, far beyond any structured event payload VibeWarden emits. Also fixed upstream and relevant here: a data race in `NewPeriodicReader` and precision loss for large `int64` sums and histograms. No new module paths, so no new licenses. No code changes were needed.

### Security

- **chore(deps): embedded Caddy 2.11.4 -> 2.11.7 (supersedes #1567).** Deferred from the v0.22.1 batch for its own verification; this is that verification. There is no 2.11.5. 2.11.6 is a large security-hardening release (wrong upstream connection with `forward_auth` + `reverse_proxy` in GHSA-6365-7ppr-5r92, path canonicalisation after `strip_prefix`, hop-by-hop headers stripped from `101` responses, completion of the CVE-2026-52844 fix) and 2.11.7 fixes its regressions: an HTTP/2 nil-pointer panic while the proxy still reads a request body, SSE over HTTP/1.1 cut off 60 s after a `POST` body, and quiet HTTP/2 streams reset after `write_idle`. 2.11.6 alone would have broken VibeWarden's streaming upstreams (SSE, chunked LLM output through the circuit breaker); 2.11.7 is the first safe target. Each 2.11.6 breaking change was checked against how VibeWarden builds its Caddy JSON: **request header block capped at 16 KiB** (was Go's 1 MB), answered with `431`. This is the one change a user can see: it now bounds `input_validation.max_header_size` / `max_header_count` from above, so `vibewarden.reference.yaml` and `llms-full.txt` now say so. It is kept, not overridden: a security sidecar should not loosen a slowloris and header-flood mitigation by default, and a Kratos session cookie plus a typical JWT is far below it. **Default 1-minute idle read/write timeouts** only fire when a transfer makes no progress at all, which VibeWarden's own `server.read_timeout`/`write_timeout`/`idle_timeout` keys do not change. **Request headers containing `.` are dropped** on ingress, like underscores since 2.11.4; the identity headers VibeWarden injects (`X-User-*` and configured claim headers) are set by its handlers after that filter runs. Not reachable here: `client_auth` wildcard inheritance (no mTLS), the admin `/load` status code (VibeWarden calls `caddy.Load` in-process), stricter Caddyfile validation (VibeWarden emits JSON), `method` matcher normalisation. The Go 1.26 floor is already met (1.27.3). Transitive moves include certmagic 0.25.6, quic-go 0.63.0 and acmez 3.1.7. Six new module paths, all on the approved list: `cel.dev/cel-go` (Apache-2.0), `github.com/nlnwa/whatwg-url` (Apache-2.0), `github.com/dlclark/regexp2/v2` (MIT), `github.com/dunglas/go-urlpattern`, `github.com/dunglas/httpsfv` and `github.com/bits-and-blooms/bitset` (BSD-3).

## [v0.22.1] — 2026-10-23

### Security

- **chore(deps): batch the Dependabot PRs of 2026-10-19 plus the Go minors it had not proposed yet (supersedes #1509, #1510, #1544, #1545, #1546, #1552, #1555, #1558, #1560, #1561, #1562, #1563, #1564; rejects #1557).** The trigger is govulncheck: the Security workflow was red on every open PR with GO-2026-6611, -6612, -6613 and -6617, reachable from `caddy.Adapter.Reload`, the JWT adapter and the TLS cert monitor through `net/http`'s bundled HTTP/2 and `golang.org/x/net/http2`. Dependabot's `x/net` 0.59.0 and `golang:1.27.2-alpine` were both short of the fix, so this goes further: **Go 1.27.3** (released 2026-10-22, newer security backports) at every pin site the toolchain-match rule ties together (`toolchain go1.27.3` in `go.mod`, `golang:1.27.3-alpine` in the `Dockerfile`, `go-version` in `ci.yml`, `release.yml` and `release-dryrun.yml`) and **`golang.org/x/net` 0.61.0**. govulncheck now reports zero reachable vulnerabilities. **`go-jose/v4` 4.1.4 -> 4.1.6** is security-relevant on its own: 4.1.5 hardens JWS/JWE parsing (per-signature key choice, curve check on verify, JSON depth limit) and 4.1.6 fixes GHSA-mgcc-cww5-fp2q by capping JWK RSA moduli at 4096 bits. That cap is the one behaviour change a user can see: a JWKS endpoint serving an RSA key larger than 4096 bits is now rejected at parse time; `MaxRSAModulusBits` exists upstream but is not exposed, since no mainstream IdP issues such keys. The removed `jose.RandReader` is not used here. Other Go bumps: `x/term` 0.47.0, `x/time` 0.16.0, `moby/moby/api` 1.56.1, `pgx/v5` 5.11.0 (its new `Rows.TypeMap` method breaks only custom `Rows` implementations, and none exist here), `go-redis/v9` 9.23.0 (the removed `FullDuplexFastSubmit`, `ClientSideCacheRefreshRecencyWindow` and `LRUClock` are not used), `prometheus/client_golang` 1.25.0 (its breaking changes are confined to `api/prometheus/v1`, which is not imported) and `golang-migrate/v4` 4.20.1. `comm` of old and new `go.sum` module paths shows **zero new module paths**, so no new licenses to review. `golangci-lint` moves from v2.13.2 to **v2.15.0** in CI: the v2.13.2 binary cannot read go1.27.3 export data (`export data version 5 is greater than maximum supported version 4`) and fails typecheck on every package; v2.15.0 reports 0 issues. Images: `curlimages/curl` 8.23.0 (still `curl_user`, `/entrypoint.sh`, checked on the registry config), `prom/prometheus` v3.15.0 (deprecates `--log.level` and `--enable-feature=xor2-encoding`, neither of which the compose files pass) and `grafana/loki` 3.7.8 (gRPC and `x/net` security fixes), each bumped at both pin sites so `TestTemplateImagePins_MatchDevCompose` stays green; that test is what failed on #1563, which bumped only the dev compose file. Examples: demo-app `modernc.org/sqlite` 1.61.0 (past Dependabot's 1.60.1; requires Go 1.26 and pins `modernc.org/libc` 1.79.0, which `go get` carried along), Next.js example `next` 16.4.2 with `react`/`react-dom` 19.3.1 in one lockfile regeneration, plus `source-map-js` 1.2.2 for GHSA-68fv-2mgg-jv7q, which `npm audit` flagged in that lockfile. The example builds cleanly. **Rejected: `openbao/openbao` 2.5.5 -> 2.7.1 (#1557)**, the same hold as #1501 (non-root uid 100 from 2.6.0, `file` storage backend removed in 2.7.0). It got through because Dependabot reports the `quay.io/openbao/openbao` pin as `openbao/openbao`, so the existing ignore rule never matched; a second rule under that name now covers it. **Deferred**: Caddy 2.11.4 -> 2.11.7 and OpenTelemetry 1.46 -> 1.47 (logs API and SDK go from 0.22 to their first stable 1.47) are not in this batch; Caddy 2.11.5/2.11.6 carry security-hardening breaking changes and new default idle timeouts in the proxy VibeWarden embeds, which need their own verification.

## [v0.22.0] — 2026-09-12

### Added

- **feat(#1478): per-client-IP lockout on failed admin-token attempts (ADR-114).** `AdminAuthMiddleware` runs at plugin priority 30, ahead of the rate limiter at 50, and `/_vibewarden/*` is unconditionally exempt from rate limiting anyway, so nothing throttled repeated `X-Admin-Key` guesses against `/_vibewarden/admin/*` — every wrong token cost the attacker one 401 and cost you one `audit.auth.failure` line. Ten consecutive failures from one client IP within a 1-minute window now lock that IP out for 1 minute: further requests get `429 Too Many Requests` with a `Retry-After` header and the error code `too_many_failed_attempts` (**not** `rate_limit_exceeded` — a lockout is a different condition with a different remedy), and the token is never compared on that path. A successful authentication clears the counter; the cooldown expiring resets it to zero, so there is no permanent lockout. The token is 256 bits compared in constant time, so this is defence in depth plus an audit-log-volume fix, not a critical patch. The policy is a pure domain state machine (`internal/domain/authguard`, `now time.Time` passed in) behind a new `ports.AuthLockoutGuard`, implemented by an in-memory guard capped at 10 000 client IPs with inline eviction — idle entries are swept first, so an attacker cycling source IPs cannot evict an active lockout, and there is no background GC goroutine to leak per handler `Provision`. The guard is **one shared instance** published through `RuntimeServices`: a Caddy config carries up to three `AdminAuthHandler` instances (admin route, config route, catch-all), and per-handler state would have handed an attacker three separate budgets; it is built once per `vibew serve`, so a config hot-reload does not hand out a fresh budget either. Two deliberate carve-outs: the tokenless admin UI (`/_vibewarden/admin/ui/*`) sits above the check, so console assets never feed the counter and are never throttled; and a request whose client IP cannot be resolved skips the lockout entirely and is evaluated against the token as before, because keying on the empty string would let one attacker lock out every unidentifiable client. `X-Forwarded-For` is not honoured, so behind a connection-terminating proxy the counter degrades to a single global one for admin traffic — it throttles harder, never less. No new config keys (threshold, window and cooldown are fixed exported constants) and no new dependencies.

- **test(#1307): the WAF benchmarks now scan something — body, query parameters and headers (audit `audit:2026-05-03`).** Both bench requests were built by `newBenchRequest()`, a bare `GET /api/resource` with no body, no query string and none of the three headers `waf.ScanRequest` inspects (`Cookie`, `Referer`, `User-Agent`). Every published WAF number was therefore scan *setup*: the 8 KB body buffer was allocated, the query map was built, and then zero rules were evaluated against zero locations. Both request shapes now carry two query parameters and a 117-byte browser `User-Agent`, and a new `BenchmarkProxy_WithWAF_WithBody` adds the same 37-byte JSON payload the domain-level `BenchmarkScanRequest_Typical` uses, so the difference between the two benchmarks is exactly the body scan. A companion `BenchmarkProxy_DirectPassthrough_WithBody` is the baseline for it: a `POST` with a body costs more to construct than a bodyless `GET`, and charging that to the WAF would overstate the overhead. Re-measured on an M1 Max with Go 1.27 (the previous numbers came from a Rosetta VM), **WAF overhead is +26.5 µs on the bodyless shape and +33.9 µs with the body**, not the ~1.4 µs the docs claimed. The headline finding is that cost tracks **inspected bytes, not the presence of a body**: the 37-byte payload adds 7.4 µs, about 0.2 µs per byte, and at that rate the long `User-Agent` costs several times more than the JSON body. `docs/performance.md` is re-derived around that (both results tables, the WAF and AllMiddleware observations, the request-shape and limitations sections), and `docs/faq.md`'s "under 3 microseconds per request" is replaced by the same guidance, since a single headline number is what made this wrong in the first place. Absolute cost is still ~0.03 ms against a < 2 ms P50 WAF budget. Benchmarks and docs only — no production code changed.

- **test(#1305): coverage backfill for the four `internal/app` packages that sat below the CLAUDE.md 80% floor (audit `audit:2026-05-03`).** `app/upgrade` 76.7% → 89.7%, `app/generate` 75.3% → 87.4%, `app/reload` 84.7% → 91.6%, `app/env` 82.9% → 89.0%. The tests target the cold spots the audit named, not line count: `installBinary`/`atomicReplace`/`extractTarGz`/`downloadFile` (the binary-swap path that rewrites the user's `vibew` on disk — its rollback, temp-file-cleanup, permission-retry, corrupt-archive and non-200 branches were all unverified), `resolveProjectRoot`/`WithConfigSourcePath`/`copyVibewardenYAML`/`generateObservability` plus the `Generate` failure-wrapping paths, the `os.Getwd` fallback and both loader error paths of the ADR-102 env resolver, and the reload event-emission helpers driven through a *failing* event sink to prove that a broken log never aborts a reload or leaves the site registry inconsistent. The two rollback branches of the multi-site reload service are covered too (both functions now at 100%): `markSiteError` when the config fails to load *and* the site name is not DNS-safe, so nothing is recorded in the registry, and `rollbackSite`'s no-previous arm, where a proxy reload that fails after a previously-unknown site was added must undo the partial add. `internal/app/validate` (79.2%, `RunChecks` at 0%) is included so no `internal/app` or `internal/domain` package is left under the floor. The sudo-retry branch of `installBinary` is exercised through a stub `sudo` on `PATH`, so the suite never escalates privileges. No production behaviour changes beyond the `#1305` fix below.

- **feat(#1258): install the CLI with `npm install -g @vibewarden/cli` (ADR-112).** VibeWarden's audience mostly has Node installed and reaches for npm before a pipe-to-shell, which also offers no version pinning and no registry discoverability. The new zero-dependency package lives at `npm/` in this repo: `postinstall` downloads the release archive for the package's *own* version (the npm version is always the VibeWarden release version, so `@X.Y.Z` pins exactly and bare `latest` follows the newest release), verifies its SHA-256, extracts `vibew` into `vendor/`, and a Node shim at `bin/vibew` spawns it. The installed binary is byte-identical to the GitHub Release artifact. **Checksums are embedded in the published npm tarball at publish time, not fetched at install time** — a checksum fetched from the same host as the artifact only proves transport integrity, while an embedded one is pinned by your lockfile's integrity hash; combined with `npm publish --provenance` this is the most verifiable install path VibeWarden offers. Nothing unverified ever becomes executable: the archive is verified in memory and the binary is atomically renamed into place only after the digest matches. Unsupported platform, network failure, HTTP 404, redirect loop, checksum mismatch and `EACCES` each exit 1 with a distinct, actionable message rather than a generic "install failed". Zero runtime and install-time dependencies — `node:https`/`zlib`/`crypto`/`fs` only, including a hand-rolled tar reader, since the obvious helpers (`tar`, `adm-zip`, `yauzl`) are ISC, outside the approved license set. Publication is a new `npm` job in `release.yml` gated on the release job, idempotent on re-run, with prereleases going to the `next` dist-tag so they can never land on `latest`. The publish step is additionally gated on `NPM_TOKEN` being set, so a `v*` tag pushed before the npm org is claimed skips publishing with a workflow notice instead of failing the whole Release workflow on an unauthenticated `npm publish`. `scripts/install.sh` is unchanged and stays the documented path for machines without Node; both install commands are now emitted in the agent kickoff prompts (`vibew prompt-template`, ADR-101) and a golden test fails if either is dropped. **Native Windows is not covered**: `.goreleaser.yml` builds `linux` and `darwin` only, so no Windows binary has ever been published; `win32` gets an explicit error pointing at WSL2 and the shell installer. **`vibew upgrade` must not be used on an npm install** — it replaces the binary inside the package's `vendor/` directory, desynchronising it from the package version until the next `npm install -g` silently reverts it; documented in `docs/upgrading.md` and the package README, with a follow-up needed to make the binary refuse. Requires Node >= 22; `make check` now runs the package's `node --test` suite.

- **feat(#1306): container resource limits on the generated `vibewarden` sidecar service (ADR-111).** Neither compose template capped the sidecar, so a memory leak or a goroutine explosion in it consumed host RAM/CPU/PIDs until the VPS died — taking down the app the sidecar exists to protect. Three new keys under the existing `server:` block render as `mem_limit`, `cpus` and `pids_limit` on the `vibewarden` service in both `docker-compose.yml.tmpl` (single-app) and `sidecar-compose.yml.tmpl` (multi-app): `server.mem_limit` (default `"512MB"`, accepts `"512M"`/`"1GB"`/a plain byte count), `server.cpu_limit` (default `1.0`, in cores) and `server.pids_limit` (default `200`). Setting one to `0` (or `""` for `mem_limit`) **omits the key entirely** rather than emitting a `0`; negative or malformed values are rejected by `vibew validate` / `vibew bundle` with the field named, e.g. `server.cpu_limit must be >= 0 (0 disables the limit), got -0.5`. The memory cap also emits `GOMEMLIMIT` at 90% of the byte count: without it, capping memory would make the sidecar *more* likely to be OOM-killed, because the Go GC never sees the cgroup ceiling. `GOMAXPROCS` needs no counterpart — Go has read the cgroup CPU quota by default since 1.25. The legacy service-level keys were chosen over `deploy.resources.limits` on support-breadth grounds; both spellings were verified enforced under plain non-swarm `docker compose up` on Docker 29.7.2 / Compose v5.3.1. Enforcement is proven by `test/integration/compose_limits_test.go`, which starts a real container from the rendered file and asserts `HostConfig.Memory=536870912`, `NanoCpus=1000000000`, `PidsLimit=200` via `docker inspect` — a rendered-string assertion would pass just as happily against a key Docker ignores. These three keys are **generate-time only**: the running sidecar never reads them, so changing one requires regenerating and recreating the container, not a restart. No new dependencies.

- **feat(#1311): `server.max_connections` — a concurrent-connection cap on the sidecar's listeners (ADR-110).** Read/write/idle timeouts bound how long a connection lives, not how many exist, so a connection flood could exhaust the process's file descriptors and take down the sidecar together with the app it protects. The new integer key under the existing `server:` block defaults to `1000`; `0` explicitly disables the cap, and a negative value is rejected by `vibew validate` / `vibew bundle` with `server.max_connections must be >= 0 (0 disables the limit), got -N`. Once the cap is reached, further connections are **accepted and immediately closed** — established connections and in-flight requests are untouched. Enforcement is a new Caddy listener wrapper module, `caddy.listeners.vibewarden_conn_limit`, emitted ahead of an explicit `{"wrapper": "tls"}` entry so the cap applies to the raw TCP listener rather than to post-handshake connections; `golang.org/x/net/netutil.LimitListener` was rejected because it blocks in `Accept` (accept-and-hang) instead of refusing. Refusals are counted and summarised in a `Warn` at most once per 30s, so a flood cannot turn into a denial of service against the log sink. Two documented limits: the cap is per listener, so the process ceiling is `2 × max_connections` while the port-80 HTTPS redirect server runs (self-signed and external TLS providers, which is why that listener is capped too); and HTTP/3 is not covered, because QUIC multiplexes every connection over one UDP socket and cannot exhaust descriptors. No new dependencies.

### Changed

- **BEHAVIOUR CHANGE (#1511): the `auth.ui` block now takes effect on projects that already set it, and `auth.ui.mode: custom` finally stops serving the built-in pages.** `auth.ui.*` was accepted and validated but never reached the auth plugin, so every existing `auth.mode: kratos` project has been running on the adapter's own defaults. Fixing that changes two things you can see at runtime. **Colours:** a project that set `primary_color`/`background_color` gets those colours for the first time, and a project that set neither switches from the adapter fallback `#F3F4F6` to the documented `auth.ui.background_color` default `#1a1a2e`, so the built-in login page goes from light grey to dark. Set `auth.ui.background_color: "#F3F4F6"` to keep the old look. **Custom mode:** a project on `auth.ui.mode: custom` was still being served (and routed) the built-in `/_vibewarden/{login,registration,recovery,verification,settings}` pages as a de facto fallback; it now gets no built-in pages at all, and unauthenticated requests redirect to its own `auth.ui.login_url`, which is what that mode always claimed to do. If that URL is stale or unrouted, login breaks on upgrade, so verify it before regenerating; see the migration note in `docs/upgrading.md`. One more upgrade-time edge: `auth.ui.logo_url` is now validated as a browser asset URL, so a previously inert malformed value (`logo.png`, `javascript:...`, `//host/x`) fails `Config.Validate()` on the startup path and the sidecar refuses to boot rather than warning.

- **BEHAVIOUR CHANGE (#1478): the admin API can now answer `429`, and the tenth failed admin-auth attempt is reported under a new audit event type.** Any client or script that treats "not 200 and not 401" as a transport error against `/_vibewarden/admin/*` sees a new failure mode; the 429 carries `Retry-After` and, deliberately, no `WWW-Authenticate`. The new `audit.auth.lockout` event type is additive, so consumers switching on `event_type` keep working — but the failure that trips the lockout now emits `audit.auth.lockout` **instead of** `audit.auth.failure`, and requests arriving during the cooldown emit no audit event at all, so brute-force detectors that count `audit.auth.failure` will see fewer of them. Collapsing a probing episode into one audit record is the point of the change. `schema/v1/event.json` is untouched: the `audit.*` stream is a separate JSONL wire format that has never been described there (ADR-114 §7). A team sharing one egress IP can lock itself out for a minute by fat-fingering the token ten times; it is self-healing, and the admin console keeps loading.

- **BEHAVIOUR CHANGE (#1306): regenerating now produces a resource-capped sidecar where it previously had none.** Any existing project that re-runs `vibew generate` or `vibew bundle` gets `mem_limit: 536870912`, `cpus: "1"` and `pids_limit: 200` on its `vibewarden` service, plus `GOMEMLIMIT`. That is the point of #1306, but it is a tightening: on a constrained or unusually loaded host the sidecar can now be OOM-killed by a limit VibeWarden chose (with `restart: unless-stopped` that costs seconds of proxy downtime instead of a dead host). Tune `server.mem_limit` / `server.cpu_limit` / `server.pids_limit`, or set them to `0` to restore the previous uncapped behaviour. **Only the `vibewarden` service is affected** — `app`, `kratos`, `postgres`, `redis` and `openbao` stay uncapped — and projects using `overrides.compose_file` get no limits at all, since that file is copied verbatim.

- **chore(#1505): batch the four Dependabot image-pin PRs of 2026-09-04 (supersedes #1499, #1500, #1501, #1502) -- one bump applied, two rejected, one obsolete.** Second batch after #1495 / PR #1498. **Applied:** `grafana/grafana-oss` 13.0.1 -> 13.0.2 (#1502), a patch, bumped at both pin sites (dev compose and `docker-compose.yml.tmpl`) so the drift guard from #1298 stays green. Verified on the real image: `/api/health` reports `"version": "13.0.2"` with `"database": "ok"`, and the exact compose healthcheck command (`wget -q --spider http://localhost:3000/api/health`) still runs inside it, which is not a given after Loki 3.7 went distroless and broke that pattern in #1495. **Rejected: `quay.io/openbao/openbao` 2.5.5 -> 2.6.2 (#1501)**, reaffirming the deliberate 2.5.x hold from #1291 (PR #1469). The rejection is now proven rather than argued: `docker run --entrypoint id` reports `uid=100(openbao)` on 2.6.2 against `uid=0(root)` on 2.5.5, and `seed-secrets` writes the generated root token and unseal key back into the owner-only bind-mounted `.credentials` file (`0600`, host-uid-owned since #1458), so the generated bundle's seeding step fails as a non-root uid. 2.6.0 also deprecates the `file` storage backend the prod profile uses, for removal in 2.7.0. Both reasons need a verified upgrade with a credentials-ownership fix and a storage migration, not a version-sync commit, so the pin stays and a Dependabot `ignore` rule now covers it. That rule lists **`version-update:semver-minor` as well as `semver-major`**, unlike the postgres and redis rules from ADR-113: the break arrives on a minor here, so a major-only rule would have let 2.6.x straight back in. Patch releases within 2.5.x keep flowing, so security patching is unaffected. **Rejected: `maven` `3.9-eclipse-temurin-25-alpine` -> `3-eclipse-temurin-26-alpine` (#1499).** The Spring Boot example's `pom.xml` sets no `<java.version>`, so javac targets whatever JDK the build stage ships; a Temurin 26 build stage against the Temurin 25 runtime (bumped in #1495) emits class-file version 70 and the container dies at start with `UnsupportedClassVersionError`, having built perfectly green. Both stages stay on Java 25, which is the LTS. Dependabot treats the two images as independent and has now proposed the split in both directions (runtime-only in #1494, caught by hand in #1495; build-only here), so the fix is structural rather than another manual catch: the `maven` image is ignored outright on the `docker` entry, leaving the runtime `eclipse-temurin` bump as the single trigger for moving the pair by hand. Ignoring `maven` entirely costs nothing because its `3.9-...` tag is floating: Maven's own patch releases arrive on the next rebuild without a PR. The manual half is closed by a new **`TestSpringBootExample_BuildAndRuntimeShareJavaMajor`**, a fourth pin site with a constraint no tag-equality check can express, since the two images have different names and nothing in `image_pins_test.go` compared them. It was verified to fail against the exact #1499 diff before being committed. The example was rebuilt and run once on the unchanged pins: HTTP 200, `openjdk version "25.0.4" ... Temurin-25.0.4+7 (build 25.0.4+7-LTS)`. **Obsolete: `docker` `27-dind` -> `29-dind` (#1500).** `test/fixtures/deploy-server/` is an orphan. Its only consumer, `test/integration/deploy_multisite_test.go`, was deleted by the `vibew deploy` sunset (#1051, PR #1064, ADR-086); nothing in the repo has referenced the fixture since, so the bump would have maintained a corpse. The fixture is deleted along with its `/test/fixtures/deploy-server` entry in `.github/dependabot.yml`, and the `make integration` comment that still advertised "Docker-in-Docker scenarios" is corrected to what `test/integration/` actually holds. Also fixes a stale cross-reference in the dev compose: the OpenBao pin comment named `TestOpenBaoImagePin_TemplateMatchesDevCompose`, which #1298 generalised into `TestTemplateImagePins_MatchDevCompose`. **No user-visible change beyond Grafana**: regenerating picks up `grafana-oss:13.0.2`, which only affects projects running the `observability` profile.
- **chore(#1495): batch the ten open Dependabot image-pin PRs — eight bumps applied, two majors deliberately rejected (ADR-113, supersedes #1485-#1494).** PR #1484 (#1298) taught Dependabot to see the compose and example-Dockerfile image pins, and it immediately opened ten PRs. **Applied:** `grafana/loki` 3.6.10 → 3.7.7, `prom/prometheus` v3.11.2 → v3.14.0, `curlimages/curl` 8.19.0 → 8.22.0 (dev compose + `docker-compose.yml.tmpl` for all three), `golang` 1.26 → 1.27 in `examples/demo-app` (with `go.mod` `go 1.27`, or our own `RuleToolchainMatch` doctor check fails on our flagship example), `node` 22 → 26 in `examples/nextjs` (3 stages) and `examples/node-express` (2 stages), `python` 3.13 → 3.14 in `examples/python-flask` (2 stages), and `eclipse-temurin` 21 → 25 in `examples/spring-boot` — **both** stages, since Dependabot's #1494 touched only the `-jre-alpine` runtime and leaving `maven:3.9-eclipse-temurin-21-alpine` behind would have hidden a JDK-21-builds-for-JRE-25 drift until someone set `<java.version>`. `grafana/promtail` goes to **3.6.11, not 3.7.7**: Promtail has no 3.7 line — 3.6.11 (2026-05-13) is its last release, since Grafana deprecated it in favour of Alloy. 3.6.11 pushes to Loki 3.7.7 over the stable `/loki/api/v1/push` v1 API, so the divergence is safe but permanent, and it is commented at both pin sites because the drift guard keys on image *name* and cannot catch it. **Rejected:** `postgres` 17 → 18 (#1489) and `redis` 7 → 8 (#1485) stay pinned, with a rationale comment at every pin site and `version-update:semver-major` ignore rules on the `docker-compose` Dependabot entry so they stop reopening weekly; minor and patch updates keep flowing for both. Postgres 18 changes the catalog version, so every existing `kratos-db` volume refuses to start, and PG18's checksum-enabling `initdb` makes even the `pg_upgrade` escape hatch require `--no-data-checksums`; nothing in PG18 is reachable from VibeWarden. The Redis rejection is **not** the license argument the issue assumed: `redis:7-alpine` is 7.4.x, dual RSALv2/SSPLv1, and has been off the approved list since March 2024, while `redis:8-alpine` adds AGPLv3 as a third option — pinning 7 buys no license improvement, and ADR-113 rules that the approved-license list governs linked and redistributed code, not a third-party server image the user's own daemon pulls and VibeWarden talks to over a socket. The real reasons are that our entire Redis surface is `HMGET`/`HMSET`/`EXPIRE` in one `EVAL`'d script plus `PING` (Redis 8 neither breaks nor improves it) and that `redis:8-alpine` bundles the query/JSON/TimeSeries/Bloom modules at 39.0 MB against 16.3 MB — a 2.4x size increase on a token-bucket hash. The destination is Valkey (BSD-3, 21.2 MB), tracked by #1497; the pin and the ignore rule go away together when it lands. **Third pin site closed:** `TestIntegrationTestImagePins_MatchDevCompose` in `internal/config/templates/image_pins_test.go` now walks `internal/` for `*_integration_test.go` and holds every testcontainers image literal to the dev compose tag. It found two Postgres pins already drifted to `postgres:16-alpine` (`internal/adapters/postgres/audit_integration_test.go`, `internal/adapters/kratos/adapter_integration_test.go`), so CI had been certifying a major nobody runs; both are now on 17. **Two things the bump forced that the design did not predict.** (1) `grafana/loki:3.7.x` is **distroless** — the image holds `/usr/bin/loki` and nothing else — so the `/ready` healthcheck in both compose files died with `exec: "/bin/sh": no such file or directory`, the container was marked unhealthy, and every `condition: service_healthy` dependent refused to start. Docker cannot probe a container from outside, so loki's healthcheck is removed and its three dependents (promtail, otel-collector, grafana) move to `condition: service_started`, exactly as `otel-collector` already does for the same reason; all three retry their own pushes and queries. Verified after the change on a regenerated demo-app stack: `/ready` returns 200 once warm and promtail 3.6.11 lines are queryable out of Loki 3.7.7 under the `container` label, so the cross-version push path is proven by data landing, not by a green container. (2) **`examples/node-express` had never built** — on `node:22-alpine` either, so this is not a Node 26 regression. `COPY package.json package-lock.json* ./` copies nothing (the example deliberately ships no lockfile) and the following `npm ci --omit=dev` hard-fails with `EUSAGE`; it is now `npm install --omit=dev --no-audit --no-fund` with a comment. All five bumped examples were then built **and run**, each answering 200 on its health endpoint; the Spring Boot one reports Java 25.0.4 with Tomcat 11.0.24 and needed no `<java.version>` change. **Regenerating picks up the newer Loki, Promtail, Prometheus and curl images**, which only affects projects running the `observability` profile, and the generated compose file now carries the Postgres and Redis pin rationale as comments into the user's own stack.
- **chore(#1459): bump the Go toolchain from go1.26.5 to go1.26.6.** govulncheck reported 7 stdlib vulnerabilities in go1.26.5, all fixed in go1.26.6, which kept the required `Go Vulnerability Check` red on every code PR. Pinned consistently in `go.mod`, `Dockerfile`, and the CI workflow `go-version` inputs (`ci.yml`, `release.yml`, `release-dryrun.yml`), keeping the toolchain single-sourced as in the go1.26.5 bump. No API changes.
- **chore(#1459): patch four Trivy-flagged module CVEs.** `golang.org/x/crypto` v0.54.0 → v0.55.0 (CVE-2026-56854, critical), `golang.org/x/mod` v0.37.0 → v0.40.0 (CVE-2026-56864/56865), `google.golang.org/grpc` v1.82.1 → v1.83.1 (CVE-2026-84304), `github.com/moby/go-archive` v0.2.0 → v0.3.0 (CVE-2026-17106). Also bumps the direct dependency `golang.org/x/net` to v0.58.0 (supersedes Dependabot #1448) and the coupled MVS updates `cel.dev/expr` v0.25.2, `moby/sys/sequential` v0.7.0, `moby/sys/user` v0.4.1, `golang.org/x/text` v0.41.0, `golang.org/x/tools` v0.49.0. The required `Trivy Vulnerability Scan` check fails on every code PR until these land.
- **chore(#1454): batch the outstanding dependency updates (supersedes Dependabot #1432, #1443, #1444, #1445, #1447, #1450, #1451, #1452, #1453).** Every bump was audited against the exact call sites VibeWarden uses; `comm` of the old and new `go.sum` module paths shows **zero new module paths** in either Go module, so no new licenses required review.
  - **OpenTelemetry group** — `go.opentelemetry.io/otel` and the `metric`/`trace`/`sdk`/`sdk/metric` modules v1.44.0 → v1.46.0, `log`/`sdk/log`/`otlploghttp` v0.20.0 → v0.22.0, `exporters/prometheus` v0.66.0 → v0.68.0, `contrib/bridges/otelslog` v0.19.0 → v0.20.1. Our surface (`internal/adapters/otel/`, `internal/middleware/`, `internal/adapters/log/`) is the stable `otel`, `metric`, `trace`, `propagation`, `attribute`, `codes`, `sdk/{trace,metric,log,resource}` and OTLP/Prometheus exporter constructors — all unchanged across these releases. The same pass pulls the remaining OTel indirects into lockstep (`contrib` instrumentation/propagators/exporters → v0.71.0 / v1.46.0, `otel/exporters/stdout*` and the gRPC OTLP variants → v1.46.0 / v0.22.0, `proto/otlp` v1.11.0), which closes the version skew tracked in #1297.
  - **`github.com/redis/go-redis/v9`** v9.21.0 → v9.22.0. Our surface is `redis.NewScript` + `Script.Run(...).Int64Slice()` (`internal/adapters/ratelimit/redis_adapter.go`) and `redis.Cmdable`/`ParseURL`/`Options`/`NewClient` (`internal/plugins/ratelimit/plugin.go`); none of it changed.
  - **`github.com/santhosh-tekuri/jsonschema/v6`** v6.0.2 → v6.0.3 (patch). Used only in `internal/domain/llm/response_validator.go`.
  - **testcontainers group** — `testcontainers-go` and the `postgres`/`redis` modules v0.43.0 → v0.44.0. These are integration-test-only (`//go:build integration`); `go vet -tags integration ./...` is clean across the whole repo.
  - **Docker base image and Go toolchain** — `golang:1.26.6-alpine` → `golang:1.27.1-alpine`. Go 1.27 is the current stable release, and our own `RuleToolchainMatch` doctor check compares the builder-stage tag's major.minor against the `go` directive, so the base-image bump is carried through to `go 1.27` / `toolchain go1.27.1` in `go.mod` and `go-version: "1.27.1"` in `ci.yml`, `release.yml`, and `release-dryrun.yml`, keeping the toolchain single-sourced as in the go1.26.6 bump. The pinned `golangci-lint` in `ci.yml` goes to v2.13.2 with it: v2.11.4 is built with Go 1.26 and exits 3 on the `go 1.27` directive, which kept the required `Lint` check red. The documented Go prerequisite follows too — the README badge and the `CONTRIBUTING.md` prerequisite now read 1.27.
  - **Examples** — demo-app `modernc.org/sqlite` v1.55.0 → v1.57.0 (used only through `database/sql`, no direct API surface); Next.js example `next` 16.3.0 → 16.3.4 (`npm audit` also resolves `nanoid` to 3.3.18, clearing GHSA-2v37-7h3g-55p8; `npm run build` verified); node-express example `express` ^4.21.2 → ^5.2.1; spring-boot example `spring-boot-starter-parent` 3.5.5 → 4.1.1.
  - The two example majors were verified by building and running them, not by skimming release notes. **Express 5** removes `res.send(status)`, `res.json(obj, status)`, `app.del`, `req.param()`, `res.sendfile` and changes path-pattern matching; the example uses none of them (literal routes, `res.json`, `req.headers`, `app.listen`) and all three endpoints return identical payloads under 5.2.1. Node ≥ 18 is required and the Dockerfile already pins `node:22-alpine`. **Spring Boot 4.1.1** moves to Spring Framework 7 and Tomcat 11 (Jakarta Servlet 6.1); the Java baseline stays 17 and the Dockerfile already builds and runs on Temurin 21. This required **dropping the `<tomcat.version>10.1.52</tomcat.version>` override** added in #650 for a Trivy finding: under Boot 4 that pin would *downgrade* the managed Tomcat 11.0.24 to a 10.1.x line that no longer matches the Jakarta EE baseline. The packaged jar was confirmed to bundle `tomcat-embed-core-11.0.24` and `spring-web-7.0.9`, and all four endpoints (`/health`, `/`, `/public`, `/protected`) were smoke-tested against the running jar. Neither major needed source changes.
  - `github.com/fsnotify/fsnotify` (#1294) is already at the latest release, v1.10.1 — no change needed.

- **chore(#1298): close the Dependabot blind spots that let container image pins drift (audit `audit:2026-05-03`).** Three gaps, one cause: Dependabot only saw a fraction of the images this repo pins. (1) The `docker` ecosystem watched `directory: /`, and it never fetches compose files at all (dependabot-core keeps only Kubernetes/Helm YAML), so the only tracked manifests were the root `Dockerfile` and `Dockerfile.goreleaser`. That is how `examples/demo-app/Dockerfile` and `test/egress/docker-compose.yml` sat on `alpine:3.21` while root had already moved to 3.24 (both are now on 3.24). `.github/dependabot.yml` now lists the seven directories that hold a Dockerfile under the `docker` ecosystem, plus a separate `docker-compose` ecosystem entry for the two that hold a compose file (`/` and `/test/egress`). `test/egress` holds no Dockerfile, so listing it under `docker` would only have produced a weekly `No Dockerfiles nor Kubernetes YAML found` job error while leaving its alpine pin unwatched. Directories are enumerated rather than globbed on purpose: a `/**` glob would also rewrite the generated bundles under `examples/demo-app/.vibewarden/` and the deliberately mismatched Dockerfile fixture under `internal/cli/cmd/testdata/`, breaking tests on a dependency PR. (2) Dependabot cannot parse `internal/config/templates/*.tmpl` as Docker manifests, and never will, so `internal/config/templates/image_pins_test.go` grows from an OpenBao-specific check into the general rule: every image pinned in any embedded template must carry the same tag as that image in the root `docker-compose.yml` (the file the new `docker-compose` entry makes Dependabot parse), or be listed in `unmonitoredTemplateImages` with a reason. A Dependabot PR against the dev compose now fails the suite until the template is bumped with it, and a new template-only image cannot be added silently. (3) Enabling that rule immediately caught five stale pins in the compose template rendered by `vibew init`, all now synced to the tags the dev stack runs: `curlimages/curl` 8.12.1 to 8.19.0, `prom/prometheus` v3.2.1 to v3.11.2, `grafana/loki` and `grafana/promtail` 3.4.3 to 3.6.10, and `grafana/grafana:11.5.2` to `grafana/grafana-oss:13.0.1`. That last one changes the image name as well as the tag, aligning the template with the dev stack (both are Grafana OSS builds, same env vars and provisioning mounts) so the pin is covered going forward. Two template images stay hand-audited because the dev stack has nothing to pin them against: `otel/opentelemetry-collector-contrib` and `jaegertracing/jaeger`. **Regenerating picks up the newer observability images**, which only affects projects that run the `observability` profile.

- **chore(#1291): bump the OpenBao image in the `vibew init` compose template from 2.2.0 to 2.5.5 and add a drift regression test.** The template is what every new deployment runs, and it had been left behind when the dev `docker-compose.yml` moved to 2.5.2, so users exercised a version nobody tested. Both OpenBao services in the template (`openbao` and `seed-secrets`) and the dev compose file now pin 2.5.5, and `internal/config/templates/image_pins_test.go` fails if the two files disagree or if the two template services disagree with each other. The pin deliberately stays on the 2.5.x line rather than the current 2.6.2: from 2.6.0 the `quay.io/openbao/openbao` image runs as the non-root `openbao` user, and `seed-secrets` writes the generated root token and unseal key back into the owner-only bind-mounted `.credentials` file (`0600`, since #1458), which that change would break. 2.6.0 also deprecates the `file` storage backend used by the prod profile for removal in 2.7.0, so the 2.6.x move needs its own verified upgrade rather than a version-sync commit.

- **chore(#1405): extract the symlink-containment check shared by the two bundle walkers into `containsPath` (`internal/app/bundle/containment.go`).** The separator-terminated check (`resolved == absRoot || strings.HasPrefix(resolved, absRoot+string(os.PathSeparator))`) was inlined in both `input_digest.go` (#1223) and `staleness.go` (#1274), and the drift between those two copies is exactly what #1274 had to fix. Both walkers now call the one helper, which is unit-tested against the sibling-prefix case the bare-`HasPrefix` bug turned on (`/proj-secret` must not be admitted when the root is `/proj`). Pure refactor: no behaviour change, no new dependencies.

- **docs(#1312): correct the stale performance-target comment on `BenchmarkScanRequest_Typical` (audit `audit:2026-05-03`).** The comment claimed a flat "< 1 ms per operation" target, which reads as a fixed per-request cost the benchmark is expected to hold. `waf.ScanRequest` evaluates the whole ruleset once per inspected value, so the cost tracks inspected bytes and a body approaching the 8 KB `maxBodyBytes` scan cap lands in the low milliseconds, past the number the comment named. The comment now states the measured baseline for the benchmark's 37-byte JSON body (~24 µs/op, 18 allocs/op on darwin/arm64, Apple M1 Max, Go 1.27), says the cost scales with inspected bytes up to the cap, and points at `docs/performance.md` for the published proxy-level figures rather than restating them. The 381 µs/op in the audit finding came from a Rosetta VM, the same measurement environment corrected in #1307. Comment only: no test or production behaviour changed.

### Fixed

- **fix(#1540): `security_headers` now covers VibeWarden's own routes, not just proxied app responses.** The handler was appended to the catch-all app route only, so every sidecar-owned route answered with no security headers at all: the built-in login page (`/_vibewarden/login`), the actual credential form, had no `X-Frame-Options` and no CSP and could be framed by another origin, the admin API (`/_vibewarden/admin/*`) returned JSON without `nosniff` on both `200` and `401`, and the Kratos surface (`/self-service/*`, `/_vibewarden/config`) was equally bare. The layout dates from #981 and was found by black-box testing of v0.22.0-rc. The handler is now emitted as a global, unmatched, non-terminal first route ahead of every plugin route, so one configured set applies to every response the sidecar serves, including `/_vibewarden/health` and the metrics route. Operator `response_headers` rules still override security headers on the app-proxied route: the global route runs before the catch-all chain and both apply their ops to the same response header map. The `security-headers` plugin no longer contributes a handler of its own — its copy landed in `ExtraHandlers`, which the catch-all chain inserts *after* the `response_headers` handler, so it ran last and silently clobbered operator rules (a real Caddy returned `DENY` from `frame_option` where `response_headers` asked for `SAMEORIGIN`); the plugin is now config validation and lifecycle only, and the override is pinned by a test that drives a real Caddy with the plugin wired in exactly as the serve path wires it. `response_headers` is applied to the app-proxied route only, never to VibeWarden's own routes, so it cannot override a security header on the login UI, the admin API or the Kratos proxy; `docs/configuration.md`, `llms-full.txt` and `vibewarden.reference.yaml` now say so. HSTS is still emitted only when `tls.enabled: true`. No config change is needed: enabling `security_headers` was always supposed to mean this. The regression test drives a real Caddy instance built from the production config and asserts the header set on `/_vibewarden/login`, the `401` from `/_vibewarden/admin/users`, and `/self-service/login/browser` matches the set on `/`; a config-shape assertion could not have caught this, since the handler JSON was correct and simply never in the chain for those paths. Removing the plugin's handler also removed the only place that resolved the structured `security_headers.csp.*` block into a header value for `vibew eject` and multi-site `serve`: both builders read the raw `content_security_policy` string, so a `csp:`-only config would have emitted no `Content-Security-Policy` at all on those two paths (single-site `serve` escaped it only because it carried a duplicate resolver). CSP resolution now lives in one place, `config.SecurityHeadersConfig.ResolvedCSP()`, called by all three `ProxyConfig` builders with both private copies deleted, and is pinned by tests asserting the header value in the generated eject and multi-site Caddy JSON rather than in the intermediate `ProxyConfig`. `securityheaders.Config` is trimmed to the three fields the plugin still reads, so nothing can mistake it for a live source of header values. The `Secure` attribute missing from the Kratos CSRF cookie, reported in the same issue, is not addressed here.

- **fix(#1536): `vibew add auth` and `vibew wrap --auth` wrote Kratos URLs the sidecar container cannot reach, so the documented auth path was broken on first run.** Both write paths (the `add auth` YAML block and the `wrap` scaffold template) pointed `kratos.public_url` / `kratos.admin_url` at `http://localhost:4433` / `:4434`, but the sidecar dials those from inside its own container, where `localhost` is the sidecar and not the `kratos` service: the admin API answered `503 service_unavailable` (`dial tcp [::1]:4434: connect: connection refused`), `/self-service/login/browser` was a 502, and unauthenticated requests were redirected off the sidecar to `http://localhost:4433/...` because the same block wrote an absolute `auth.login_url` to a port the generated stack never publishes. Both commands now write `http://kratos:4433` / `http://kratos:4434` (matching `examples/demo-app/vibewarden.yaml`, and already understood by `vibew status`, which rewrites that host to a published port when probing from the host) and omit `auth.login_url` entirely, so the middleware's sidecar-relative `/self-service/login/browser` default applies and the login flow stays on the sidecar. **Existing projects are not migrated**: a `vibewarden.yaml` already generated by either command keeps the broken values, so fix it by hand (set both URLs to the `kratos` host and delete `auth.login_url`) or delete the two blocks and re-run the command. Run the binary outside Docker and the `127.0.0.1` defaults still apply; set the URLs to whatever resolves for you. The false claim in `vibewarden.reference.yaml` that the generated compose injects `VIBEWARDEN_KRATOS_PUBLIC_URL` / `VIBEWARDEN_KRATOS_ADMIN_URL` is corrected — no such variable is emitted, so the config file is the only source of these URLs (setting them yourself in a hand-written compose file still overrides, like any key). `TestGenerate_Integration_AddAuthKratosURLsAreComposeServiceNames` and `TestNewWrapCmd_AuthKratosURLsAreComposeServiceNames` pin the invariant end to end, one per entry point: each runs the real command, loads the resulting config, generates the stack, and requires every Kratos URL host to be a service defined in that same `docker-compose.yml`. An assertion on the literal string would have been just as green before the fix.

- **fix(#1512): the built-in login page no longer links to self-service flows that are switched off.** With `selfservice.flows.registration.enabled: false` (or `recovery.enabled: false`) in Kratos, the login page still rendered "Register" and "Forgot password?", and following either landed on a flow Kratos refuses to create. The fix is one setting per flow rather than a runtime query: the new `auth.ui.show_registration` and `auth.ui.show_recovery` (both default `true`) each drive three things at once, so the page and Kratos cannot disagree. Set to `false` and the link disappears from the login page, the built-in page itself (`/_vibewarden/registration`, `/_vibewarden/recovery`) returns 404 instead of a form that cannot submit, and the generated `kratos/kratos.yml` gets `selfservice.flows.<flow>.enabled: false`. `show_registration: false` is the closed-registration deployment where an admin creates every user. Both keys are `*bool` internally, so unset means enabled and existing projects see no change; setting either to `false` requires regenerating (`vibew generate` / `vibew bundle`) for the Kratos half to take effect. The generated-artifact half is pinned by a test that parses the rendered `kratos.yml` rather than asserting on the template string, and the config-to-HTML half by a test that starts the real plugin from a `config.Config` and greps the served page, the same end-to-end shape #1511 needed. No new config keys outside `auth.ui` and no new dependencies.

- **fix(#1511): `auth.ui` branding is actually rendered — the whole block was accepted, validated, and then dropped on the floor.** `RegisterBuiltinPlugins` never populated the auth plugin's `UI` field, so *no* `auth.ui.*` key reached the built-in pages: `app_name` and `logo_url` were never rendered (the reported bug), `primary_color` and `background_color` silently fell back to the adapter's own defaults, and `auth.ui.mode: custom` did not stop the sidecar serving and routing its own `/_vibewarden/{login,registration,recovery,verification,settings}` pages. The config → registry → plugin → page chain is wired end to end and pinned by `internal/plugins/builtin_authui_test.go`, which starts the real plugin from a `config.Config` and greps the HTML the internal UI server returns — the previous tests all constructed `authui.AuthUIConfig` by hand, which is why five dead keys stayed green. Branding now renders on all five pages: `app_name` prefixes the `<title>` and appears above the form, `logo_url` renders as an image above it. Two new keys fold in #1525: `auth.ui.favicon_url` (linked as the page icon) and `auth.ui.custom_css_url` (a stylesheet linked *after* the built-in `<style>`, so operator rules win — the escape hatch for anything the colour knobs cannot express). All three asset keys must be an absolute `http(s)` URL or a root-relative path; `javascript:`, `data:` and protocol-relative `//host` values are rejected by `vibew validate` with the key named, on top of the `html/template` escaping that already covered injection. Assets served by your own app need an `auth.public_paths` entry, or the login page cannot load them while the visitor is unauthenticated. **Two visible changes for existing projects on `auth.mode: kratos`:** a project that set `primary_color`/`background_color` gets those colours for the first time (and one that set neither now picks up the `auth.ui.background_color` default `#1a1a2e` in place of the adapter's `#F3F4F6`), and a project on `auth.ui.mode: custom` stops being served the built-in pages and is redirected to its own `login_url`, which is what that mode always claimed to do. No new dependencies.

- **fix(#1513): the admin gate accepts `Authorization: Bearer <token>` as well as `X-Admin-Key: <token>`.** The docs, the config reference and `openapi.yaml` all called `admin.token` a bearer token, and every shipped MCP tool (`vibewarden_stream_logs`, `vibewarden_watch_events`, `vibewarden_propose_action`, `vibewarden_list_proposals`) sends it as `Authorization: Bearer` — but `AdminAuthMiddleware` read only `X-Admin-Key`, so all four tools got `401 missing or invalid admin key` against a real sidecar, and the 401 then advertised `WWW-Authenticate: Bearer` for a scheme the gate did not accept. Both header forms are now accepted on `/_vibewarden/admin/*` and the config route; `X-Admin-Key` wins when both carry a value, since it is the VibeWarden-specific header while `Authorization` may be populated for an unrelated reason. The Bearer scheme is matched case-insensitively (RFC 7235) and any other scheme yields no token, failing the same constant-time compare as a wrong one — so this widens the accepted header set, not the accepted secret, and the per-IP lockout (ADR-114) covers both forms identically. The MCP and agent-loop test fakes hand-rolled a `Bearer` string comparison, which is why the suite stayed green while production 401'd; they now sit behind the real `AdminAuthMiddleware`, so this class of drift fails the build. Docs realigned with `openapi.yaml`: both spec copies gain an `AdminBearer` HTTP-bearer security scheme listed as an alternative to `AdminKey`, and `configuration.md` (with a curl example of each form), `production-deployment.md`, `index.md`, `README.md`, `llms-full.txt` and `vibewarden.reference.yaml` now name both headers.

- **fix(#1516): the generated `kratos.yml` pointed every self-service flow at `/auth/*`, a prefix the sidecar has never served.** `internal/config/templates/kratos.yml.tmpl` hard-coded `ui_url: <base>/auth/{login,registration,recovery,settings,verification,error}`, while the built-in auth UI has served `/_vibewarden/{login,registration,recovery,verification,settings}` since v0.20.0 and the auth plugin routes only those five paths. Nothing 404'd: an unmatched path falls through the Caddy route table to the upstream app, so every Kratos-*initiated* redirect (an expired login flow, the logout return URL, the error page) quietly landed on the app's own 404 instead of a login page. Following a link to `/_vibewarden/login` by hand still worked, which is what kept this hidden. The flow URLs are now derived from the config rather than hard-coded: a new `Config.AuthFlowURLs()` emits the built-in `/_vibewarden/` paths in the default `auth.ui.mode: built-in`, and in `custom` mode emits the operator's `auth.ui.*_url` values (absolute URLs as-is, a bare path resolved against `tls.domain` or `localhost:<server.port>`) — previously custom mode was ignored by the template entirely and got the same wrong `/auth/*` URLs as everyone else. Two flows have no page of their own and fall back to `auth.ui.login_url` / the built-in login page: the **error** flow, because the sidecar serves no error page and a recoverable landing beats a fall-through to the app, and, in custom mode only, the **verification** flow, because `auth.ui` has no `verification_url` key. `test/architecture/kratos_ui_urls_test.go` pins the invariant behaviourally — it starts the real auth UI handler and requires a 200 from every path the generator emits, and separately requires the auth plugin to contribute a Caddy route for each, so neither half of the pair can drift again. **Fixing this requires regenerating** (`vibew generate` / `vibew bundle`, then recreate the `kratos` container); a `kratos.yml` pinned through `overrides.kratos_config` is copied verbatim and must be edited by hand. Migration note in `docs/upgrading.md`. The boot-time warning for a `ui_url` the sidecar does not serve is deliberately left as a follow-up.

- **fix(#1526): streaming responses (SSE, chunked LLM token streams) are no longer buffered until the connection closes.** An upstream serving `text/event-stream` streamed correctly when hit directly, but through the sidecar the client got zero bytes until the response ended. Five response-writer wrappers embed `http.ResponseWriter` to capture the status code or byte count (`internal/middleware/{metrics,tracing,access_log}.go`, `internal/adapters/caddy/{circuit_breaker,timeout}_handler.go`) and none re-exported `Flush()` or `Unwrap()`. Embedding promotes `Write` and `WriteHeader` but *hides* the optional interfaces: a handler's `w.(http.Flusher)` assertion failed, and Caddy's reverse proxy, which flushes through `http.ResponseController`, could not reach the real writer because the chain had no `Unwrap() http.ResponseWriter` to walk. Every wrapper now implements both, delegating through the single helper `middleware.FlushResponseWriter`; the three status-capturing wrappers pin their status code on the first flush, since that is the point the response is committed. `Unwrap()` also restores `ResponseController` access to `Hijack` and the deadline setters for anything further down the chain. Two behavioural tests cover it (a method-set assertion would pass while the proxy silently buffered): a real HTTP server and client per wrapper and per full chain, where the handler flushes one chunk and then blocks — the test fails if the bytes do not arrive while the handler is still open — plus the same for the two Caddy modules. `test/architecture/response_writer_flush_test.go` pins the invariant by AST-scanning `internal/` for structs that embed `http.ResponseWriter` without declaring `Flush`/`Unwrap`, so the next wrapper cannot reintroduce the bug. Three settings still buffer or cut a stream **by design** and are now documented in `docs/websockets.md` (renamed in the nav to "WebSockets and streaming"): `resilience.timeout` (default `30s`) counts the whole response as one request and cuts a longer-lived stream; `resilience.retry.enabled` buffers the full response in memory so a failed attempt can be discarded, so it must stay off on streaming routes; and egress `response_validation.enabled` buffers the body to validate it against its schema.

- **fix(#1527): the built-in login, registration and settings pages now recover from an expired flow instead of demanding a refresh.** A login page left open past `selfservice.flows.login.lifespan` (kiosks, shared devices, a tab from this morning) failed every submit with "Login session expired. Please refresh." and Kratos logged *the anti-CSRF cookie was found but the CSRF token was not included*. Three bugs compounded: the submit handler re-fetched the flow without checking the status, so a `410 Gone` body was treated as a flow; it always posted the `csrf_token` captured at page load even though Kratos rotates the anti-CSRF cookie whenever it hands out a new flow; and it fed error envelopes (which have no `ui` section) into `applyFlow`, which blanked the hidden flow id and stranded every later click on the "please refresh" branch. Each page now has `startFreshFlow()`/`currentFlow()`: a dead flow is re-initialised in place via `/self-service/<flow>/browser`, the `csrf_token` is read from the flow that is about to be posted rather than from page load, a `410` or `security_csrf_violation` on the POST itself is retried exactly once against a fresh flow, and `applyFlow` ignores any body without `ui`. The page is never reloaded, so the typed identifier and password survive the recovery. Social buttons are now replaced rather than appended on re-render, which also fixes providers stacking up after a validation error. Re-initialisation content-negotiates JSON (`Accept: application/json`) and reads the flow straight out of the response body, falling back to the final URL of a followed redirect. It deliberately does **not** read the `Location` header of the `303`: with `redirect: 'manual'` a browser hands back an opaque-redirect response whose status is `0` and whose header list is empty, so that header is always `null` and the recovery would dead-end on "Could not start login session". Covered by a new behavioural suite (`make check-authui-js`) that runs the real inline page script in a Node vm against a fake Kratos modelling flow expiry, CSRF rotation and the browser's opaque-redirect filtering; it fails against the pre-fix templates.

- **fix(#1504): agents no longer post another agent's verdict, because comment bodies are now composed inline instead of read from a fixed scratchpad file.** On 2026-09-04 the reviewer agent posted "CHANGES REQUESTED" comments on PRs #1503 and #1498 whose bodies described entirely different PRs, and an architect comment on issue #1495 was corrupted the same way; the merge gate caught it only because the comment text did not match the PR. Cause: agents wrote the verdict with `cat > <scratchpad>/review.md` and posted it with `--body-file`, but the agent shell runs zsh with `noclobber`, so the redirect onto a file an earlier subagent had already created fails with `file exists:`, the heredoc write is skipped, the command list keeps running, and `--body-file` posts whatever the previous agent left behind. The scratchpad is shared by every subagent in a session, so the stale content is always someone else's review. The agents' structured return values were correct throughout — only the posted comments were wrong. `CLAUDE.md` and all eight agent definitions (`reviewer`, `writer`, `architect`, `pm`, `dev`, `auditor`, `pentester`, `release`) now require the inline form `--body "$(cat <<'EOF' ... EOF)"` and ban `--body-file` (and `--notes-file`) from a fixed path (`mktemp` plus `>|` plus a read-back check if a file is truly unavoidable); the two `--body-file /tmp/finding.md` snippets in `auditor.md` and `pentester.md` are rewritten, as is `release.md`, which wrote public release notes to the fixed path `/tmp/release-notes.md` and published them with `gh release create --notes-file`. `/issue-pipeline` gains a defence in depth: after each review round it reads what is actually posted on the PR (issue comments and review bodies) as one timestamp-tab-first-line record per comment (`--jq '.[] | "\(.created_at)\t\(.body | split("\n")[0])"'` for issue comments, `.submitted_at` for reviews, which have no `created_at`, so multi-paragraph bodies cannot run together and "newest" is decidable on both surfaces) and compares those first-line verdicts against the agents' structured verdicts, escalating with the mismatch spelled out rather than dispatching a fix round against phantom blocking items. `writer.md` also switches from `gh pr review --approve` to a `Writer Agent: APPROVED` PR comment, which is what the merge gate and the new cross-check have always looked for. Agent tooling only — no change to any shipped binary, config, or runtime behaviour.

- **fix(#1311): the connection-limit listener now records a refusal before it closes the connection (carried by #1495).** `connLimitedListener.Accept` closed the over-cap connection and only then called `noteRefusal()`, so the FIN/RST reached the client while `refused` was still at its old value and the throttled `connection refused: max_connections reached` warning had not been emitted. That is an observability gap on the real path — anything correlating a client-side reset with the sidecar's counter or log (an operator, a scrape, the behavioural test) could see the refusal on the wire but not in the numbers. The two statements are swapped so the counter and the log strictly precede the close; refusal logging is throttled to once per 30s, so this does not put log I/O on the flood path. `TestConnLimitListener_RefusesOverCap` asserts the count without polling again, which is what makes a future reordering fail: under `GOMAXPROCS=2` with 20 spinning processes it failed 9 times in 120 runs before the fix and 0 times in 120 after.

- **fix(#1305): `vibew upgrade` now actually retries with sudo when the install directory is not writable.** `installBinary` classified the failure from `atomicReplace` with `os.IsPermission`, but `atomicReplace` wraps every error it returns with `fmt.Errorf(...%w)` and `os.IsPermission` does not unwrap — so the condition was never true and the documented sudo retry was dead code. Users who installed to `/usr/local/bin` without write permission got a bare "permission denied" instead of the retry the godoc promises. Classification moves to `errors.Is(err, fs.ErrPermission)`, which unwraps. Found while backfilling coverage for the same function; the retry is now covered by a test that puts a stub `sudo` on `PATH` rather than escalating.

- **fix(#1402): per-user rate-limit audit events now record which user tripped the limit.** `audit.rate_limit.hit` was constructed with `audit.Actor{IP: clientIP}` on both branches, so a per-user 429 produced an audit entry with an empty `Actor.UserID` — you could see that a user limit fired but not whose. The user branch now threads the already-resolved user ID (context identity, falling back to `X-User-Id`) into `Actor.UserID`; the per-IP branch keeps an empty user ID, since the request has not been attributed to a user at that point. Pre-existing since the audit event was introduced, not a regression from #1279. Guarded by a table-driven test asserting the actor fields on all three paths.

- **fix(#1476): unbreak `mkdocs build --strict`, which had failed on every push to main since April and froze the published site at vibewarden.dev/docs for 4.5 months.** The `Deploy docs to vibewarden.dev` workflow aborted on 12 strict-mode warnings, all of them relative links from `docs/` to repository files that are not part of the MkDocs site and therefore cannot resolve: `../CLAUDE.md`, `../README.md#bundle`, `../CHANGELOG.md` and four `../decisions/adr-0NN-*.md` targets across `docs/architecture.md`, `docs/deploy-reference.md`, `docs/multi-app.md` and `docs/guide/bundle-to-vps.md`. All are now absolute `https://github.com/vibewarden/vibewarden/blob/main/<path>` URLs. Two of those targets were wrong independently of how they were written, and are corrected rather than merely rewritten: the ADR-085 link named a filename that never existed (`adr-085-vibew-bundle-cli.md`, actually `adr-085-vibew-bundle-compose-only.md`), and the two `README.md#bundle` links in `docs/deploy-reference.md` named an anchor README has never had, so both landed at the top of the file; they now point at `#cli-reference`, the section holding the `vibew bundle` row, and the sentence promising a flag reference points at `docs/guide/bundle-to-vps.md`, which is where the flag table actually lives. `docs/secret-management.md` linked to `../troubleshooting.md` where the page is a sibling, and the `docs/troubleshooting.md` exit-code table linked to an anchor with a doubled hyphen (`...-vibew-dev--bundle--logs`) that does not match the slug Python-Markdown generates. **Prevention:** because the deploy workflow only runs on push to main and is not a required check, nothing surfaced the breakage for 40 consecutive runs. CI gains a `docs-build` job that runs the same `mkdocs build --strict` on every pull request touching `docs/**`, `mkdocs.yml`, or either workflow file, via a new `docs` output on the existing path-filter job (kept separate from the `code` filter so docs-only PRs still skip the Go suite). No content changes beyond link targets and the one sentence reworded to match them.

- **docs(#1310): remove the last `vibew deploy` zombie references left by the ADR-086 sunset.** `config.LoadStrict`'s godoc still named `vibew deploy` as one of its two callers; the real callers are `vibew validate` and `vibew bundle` (`vibew doctor` does not call it). The canonical diagnostic fixture in `internal/domain/health/diagnostic_test.go` seeded the detail string `Check logs with: vibew deploy logs`, which reads as a real command to anyone (human or agent) using that test as the reference diagnostic shape; it now says `vibew logs`, the shipped wrapper. The "deploy was removed" paragraph in the scaffolded `AGENTS-VIBEWARDEN.md` (and its mirrors in `docs/examples/AGENTS-VIBEWARDEN.md`, `llms-full.txt`, and `docs/deploy-reference.md`) described the fallout as "cobra's `unknown command \"deploy\"` error"; all four now quote the behaviour verified against the built binary — exit 1 with `Error: unknown command "deploy" for "vibew"` on stderr. `TestRootCmd_Deploy` gains `deploy logs` and `deploy logs --lines 50` cases so the removal of the subcommand is asserted, not just the verb. No runtime behaviour changes.

- **fix(#1458): two local-host hardening fixes from the 2026-05-03 security audit (consolidates #1283, #1285).** (1) **Bundle directories are now owner-only.** Every directory `vibew bundle` creates was mode `0750`, so any other local OS user in the owner's group could list and traverse a tree that holds `.env` and `.credentials`. All four `MkdirAll` sites (`internal/cli/cmd/bundle.go`, the `writeFile` helper in `internal/app/bundle/bundle.go`, and both `.vibewarden/` creations in `internal/app/bundle/input_digest.go`) now share a single `bundle.DirPerm = 0700` constant. They had to change together: the default output directory is `.vibewarden/bundle`, so two of the sites create `.vibewarden` and `MkdirAll` is a no-op on an existing directory, which would otherwise make the on-disk mode depend on which call ran first. File modes are untouched (`.env` and `.credentials` were already `0600`). There is no retroactive `chmod`: directories created by an earlier version keep their existing mode, so tighten them by hand or delete and re-bundle. (2) **Docker daemon stderr is sanitized before it reaches the terminal.** `renderDockerUnavailable`, shared by `vibew bundle`, `vibew dev`, and `vibew logs`, echoed the captured stderr of a failed `docker` invocation verbatim, so a malicious or corrupted daemon could inject ANSI escape sequences to clear the screen, recolour text, rewrite the window title, or hide output with a carriage return. Stderr now passes through a rune state machine that drops ESC-introduced sequences (CSI, OSC/DCS/SOS/PM/APC, and short two-byte forms), C0 controls, DEL, and the C1 range `0x80` to `0x9F` (which includes the single-byte CSI and OSC forms), while preserving newline, tab, and all printable text including non-ASCII. A newline also terminates any in-progress sequence, so an unterminated OSC cannot swallow the rest of the message; escape-only stderr collapses to empty and the "Underlying error:" section is omitted rather than printed blank. Output for ordinary printable stderr is byte-identical to before.

- **fix(#1457): two `vibew dev` robustness fixes (consolidates #1308, #1309).** (1) The project walk shared by the staleness check and the input digest now hard-ignores the root-relative path `.claude/worktrees`. On this repository that subtree holds one checkout per in-flight agent task (45k files) and cost ~800ms on every `vibew bundle`; skipping it brings the walk to ~50ms. The match is on the root-relative path, not the bare directory name, so the rest of `.claude` (agent definitions, settings) still counts toward freshness and a project's own top-level `worktrees/` directory is unaffected. (2) `docker image inspect` is now bounded by a 10s deadline when the caller supplied none, so an unresponsive Docker daemon (common while Docker Desktop restarts) can no longer hang `vibew dev` startup indefinitely — a healthy daemon answers in under 200ms. A blown deadline is reported as `ports.ErrDockerDaemonNotRunning`, so the callers that already degrade gracefully on `ports.ErrDockerUnavailable` (preflight WARN, the `vibew dev` image-identity check) treat a frozen daemon exactly like an absent one instead of failing hard. Caller-supplied deadlines are honoured unchanged. No config or output-format changes.

- **docs(#1456): correct three stale documentation details (consolidates #1282, #1287, #1288).** `decisions/README.md`: the 2026-05-03 audit summary said "42 KEEP"; the index table supports 45 (69 ADRs audited − 13 demoted − 11 tombstoned). The summary now states the audited ADR range so the arithmetic stays verifiable as new ADRs are appended, and notes that supersession notes on demoted or tombstoned rows (such as ADR-079) are not part of the 3 KEEP status banners. The v0.18.7 entry below repeats the wrong "42 KEEP" and gains a correction annotation rather than being rewritten, since released entries are historical records. `decisions/adr-075-*.md`: gains the Historical banner and lineage note the audit called for but never applied: `vibew deploy` was sunset by ADR-086, and the "local resolution, no remote patching" principle now lives in `vibew bundle` (ADR-085). CHANGELOG v0.18.0: the "Migrating from v0.17.0" table and the `deploy.sh` removal note still prescribed `scp -r .vibewarden/bundle/*`, the dotfile-dropping form replaced by the tar pipe in v0.18.4 (#1217); both now show the tar pipe with an annotation, and the placeholders are bracketed per the cross-LLM literal-vs-template rule. No code changes.

- **fix(#1454): repair the `internal/adapters/metrics` integration test build.** `otel_integration_test.go` still called `provider.Init(ctx, name, version)` after the fourth `ports.TelemetryConfig` parameter was added, so `go vet -tags integration ./...` failed to compile repo-wide and the integration suite could not run. The call now passes a `TelemetryConfig` with the Prometheus exporter enabled, matching what the test asserts.

- **fix(#1535): `vibew down` is a no-op again when nothing was generated, and the integration suite is green.** Three problems, one red `make integration`. (1) `vibew down` in a directory with no `.vibewarden/generated/docker-compose.yml` exited 1 with `docker compose down: exit status 1`: the no-op summary was only reachable *after* compose had been invoked with a `-f` path that does not exist. The service now stats the compose file first and prints `No running services. Nothing to do.` before touching Docker (and before prompting for `--volumes`, so it never offers to delete data that cannot exist). (2) `vibew bundle` rendered `image:` with no value for the sidecar service, making the bundled `docker-compose.yml` invalid (`services.vibewarden.image must be a string`). `SidecarImage`/`SidecarPullPolicy` are computed from the CLI build version (ADR-106) rather than read from YAML, so the production merge that reloads the config from disk wiped them. They are recomputed after the merge. (3) The two `obs_lifecycle` integration tests called `vibew init --upstream-port`, a flag that has never existed, and swallowed the resulting error in a `t.Skipf`, so they had never once run; they now use `--port`, fail loudly on an init error, and are backed by a shared busybox fixture image that satisfies the generated `app` healthcheck (the same fixture gives `TestBundle_CLI_UpAndHealthy` the `foo-app:latest` image it always assumed but never built). The obs test also publishes the sidecar on a random high port instead of 8443 so an unrelated local stack cannot fail it. `make integration` now runs with a 900s timeout, since the obs lifecycle test really does start the whole observability profile.

- **fix(#1436): actionable diagnostic when a stale `kratos-db` volume makes `kratos-migrate` fail authentication.** `vibew dev` regenerates `.credentials`/`.env` on every run (ADR-009) while the `kratos-db-data` named volume persists, so the new Postgres password no longer matches the data already in the volume. `kratos-migrate` then dies with `password authentication failed for user "kratos"`, `docker compose up` exits non-zero on the failed `service_completed_successfully` dependency, and the user only saw a generic `starting dev environment: ...` / "Sidecar failed to start" message with no path to the cause. `vibew dev` now inspects `kratos-migrate`'s logs on that failure path and, when the Postgres auth signature is present, prints the root cause in plain language plus the exact recovery commands (`vibew down -v --yes && vibew dev`, or `vibew dev --rebuild --volumes`) with an explicit warning that recovery destroys local auth data (users, sessions). `vibew doctor` gains a matching `Kratos DB credentials` FAIL check under Local Runtime so a stack already stuck in this state is diagnosed without re-running `vibew dev`. Detection is logs-only and scoped to projects with a vibew-managed Kratos stack (`auth.mode: kratos`, `kratos.external: false`, no `database.external_url`); every other failure class, and every other configuration, falls back to the previous message with no extra Docker calls. `vibew status` is unchanged. Documented in `docs/troubleshooting.md` (new "Kratos database migration failed" section plus the new doctor row) and `llms-full.txt`. The pre-existing "Kratos schema migration failed" guidance in both files was split into an auth-error row that cross-links to the new section and a catch-all row, because the old advice (`vibew logs kratos`, then `vibew generate` and restart) named the wrong service and does not fix a stale-volume credential mismatch.

### Documentation

- **docs(#1284): mark `docs/internal/scaffold-bootstrap.md` as a historical record instead of a specification (audit `audit:2026-05-03`).** The file's directory tree was introduced by "The dev agent must create exactly this structure", but the tree is the 2026-03-20 bootstrap layout and has no `internal/cli/`, `internal/mcp/`, `internal/middleware/`, `internal/quality/`, `internal/apispec/` or `internal/schema/`, no expanded `internal/adapters/` subtree, and none of `decisions/`, `docs/`, `examples/`, `npm/`, `schema/`, `scripts/`, `site/` or `test/`. Read as prescriptive (which `docs/internal/` invites, and which an agent following the sentence literally would do), it teaches a repository layout that has been wrong for months. The heading now carries a "historical snapshot, not a specification" note, and the tree is introduced as what the bootstrap issue specified. The note sends the reader to the tree itself (`find internal -maxdepth 1 -type d`, `ls -d */`) rather than to another document: **CLAUDE.md § Directory layout** is the architectural contract, but its tree is abbreviated and has the same gaps, so labelling it "the authoritative current layout" would have reproduced the staleness this entry fixes. The same note is applied to the `## Specification` section above it, whose pinned Go 1.26.1 is stale for the same reason. Docs only.
- **docs(#1461): record as ADR-108 the decision not to embed an authorization policy engine (Casbin or similar) in the sidecar.** The sidecar's authorization ceiling is *path × method × identity attribute*, and it is already fully covered: `auth.role_paths` (Kratos role vs. path, `internal/adapters/caddy/auth_handler.go`), `auth.api_key.scope_rules` (`auth.ScopeRule` in `internal/domain/auth/scope_rule.go`), and the `X-Admin-Key` gate on `/_vibewarden/admin/` (`internal/middleware/admin_auth.go`). A policy engine adds no capability at that ceiling while costing a second configuration language next to the flat-YAML `vibewarden.yaml` the strict loader validates, a runtime-evaluated matcher whose miss mode is fail-open (the failure already shipped twice, in #1302 and #1176/#1177), and more edges on a dependency graph that is already oversized (#1299). Anything needing resource state — ownership, tenancy, per-record visibility — is the application's job, not the proxy's. The ADR records an evolution path if the need ever appears: unify `role_paths` and `scope_rules` into one rules block with *opt-in* deny-by-default (`ScopeRule` is open-by-default today, so flipping it silently would lock out live deployments), then CEL for ABAC conditions via the already-present `google/cel-go`, and Ory Keto — not Casbin — as a separate service if relation-based authz gets real demand. Documented in `decisions/adr-108-no-authz-policy-engine-in-the-sidecar.md`, with `decisions/README.md` gaining the index row and its ADR-108 reservation note discharged. No code changes.
- **docs(#1347): commit the two outstanding dependency-license waivers as ADR-109 (consolidates #1292, #1293).** `CLAUDE.md`'s approved-license list (Apache 2.0, MIT, BSD-2, BSD-3) is an allow-list, and the 2026-05-03 audit found two transitive dependencies outside it: `github.com/go-sql-driver/mysql` (MPL-2.0, reached through `caddy/modules/caddypki/acmeserver` → `smallstep/nosql`) and `github.com/zeebo/blake3` (CC0-1.0, reached through `caddy/v2` → `certmagic`). Both waivers were decided when #1292 and #1293 were closed, but the MPL ADR was only ever written to a working tree — the number it claimed, ADR-104, was later reused for the OpenBao prod-init decision, so #1292's closing comment cites an unrelated ADR and neither waiver exists in git. Both are now recorded in `decisions/adr-109-license-waivers-mpl-2-mysql-driver-cc0-blake3.md`: the mysql waiver is conditional on five conditions (indirect-only, unmodified, binary-only distribution, dormant code path, upstream remediation tracked) and lapses if any stops holding; the blake3 waiver is unconditional, since CC0 imposes no obligations. Condition 5 states the current fact — no upstream issue exists yet — and names #1467 as the owner of filing it, so a license sweep can tell a lapsed waiver from an unsatisfied condition. Waivers are per-dependency, not per-license. `decisions/README.md` gains the index row plus notes recording the ADR-104 double-assignment and the ADR-108 reservation. The approved-license list is unchanged and no code changes: both dependencies stay `// indirect` in `go.mod`.
- **docs(#1517): document the `kratos`-mode identity-header contract where auth is documented, and delete the phantom `X-Session-ID`.** `docs/identity-providers.md` documented `claims_to_headers` for `jwt` mode but said nothing about what `kratos` mode injects, so the only full description of the Kratos header set lived in one framework example. It now has an "Identity headers in `kratos` mode" section covering all four headers and their Kratos sources (`X-User-Id` ← `identity.id`, `X-User-Email` ← the `email` verifiable address, falling back to `identity.traits.email`, `X-User-Verified` ← the `email` verifiable address, `X-User-Role` ← `identity.traits.role`), that the set is **fixed** with no `claims_to_headers` equivalent, which headers can be omitted (`X-User-Id` when empty, `X-User-Email` when the identity has neither an `email` verifiable address nor a string `email` trait) versus always set (`X-User-Verified`, `X-User-Role`), the incoming-`X-User-*` strip, and the one behaviour app code most often gets wrong: on `auth.public_paths` the headers are **absent** rather than the request being redirected, so a missing `X-User-Id` there means anonymous, not error. The same block is added to `llms-full.txt`, and the AI-agent-readable summary JSON gains `kratos_headers`, `kratos_headers_configurable: false` and `session_header_exists: false`. **`X-Session-ID` never existed** — nothing in `internal/adapters/caddy/auth_handler.go` sets it, in any mode — but `docs/examples/{express,nextjs,django,rails}.md` all listed it, and the Express, Django and Rails middleware samples read it, so an app following them wired up a permanently empty session ID. The header is removed from all four; where a sample used it (Express `req.user`/pino `customProps`, Django `VibeWardenUser`/`VibeWardenIdentity`, Rails Rack env/`log_tags`) it is replaced by `X-User-Role`, which is real and was missing from the Django and Rails header tables entirely. Two drive-by fixes in the same files: the Express TypeScript `VibeWardenUser` interface declared `sessionId` but not `role`, while the function assigned `role`, so the snippet did not compile; and the tables spelled the header `X-User-ID` against the wire's `X-User-Id`. Each example now cross-links the identity-providers section. Docs only, no code changes.

## [v0.21.0] — 2026-08-05

### Added

- **feat(#1391): embedded user-management admin UI at `/_vibewarden/admin/ui` (ADR-107).** Adds a browser-based admin console for user management, served directly from the binary via `go:embed`. The UI (vanilla HTML/CSS/JS, no Node/npm, no CDN) is embedded under `internal/plugins/usermgmt/ui/assets/` and served by a new `AdminUIHandler` using stdlib `http.FileServerFS`. Static assets load without a token (carved out of the `AdminAuthMiddleware` token gate — matched against the cleaned path as an exact subtree so traversal/prefix-confusion cannot reach gated routes — while remaining hidden when `admin.enabled: false`); all data endpoints (`/_vibewarden/admin/users*`, `/events`, etc.) keep their `X-Admin-Key` requirement unchanged. The UI shows the official VibeWarden logo and a "Protected by VibeWarden" badge linking to vibewarden.dev. The JS prompts for the admin token, stores it in `sessionStorage` only, and sends it as `X-Admin-Key` per request. Works under `default-src 'self'` CSP with no policy change (no inline code, no external origins). No new dependencies.

### Changed

- **chore(#1418): bump `github.com/prometheus/client_golang` from v1.23.2 to v1.24.1.** VibeWarden's only use of this module is in `internal/adapters/otel/provider.go` (`prometheus.NewRegistry` plus `promhttp.HandlerFor` with `HandlerOpts{EnableOpenMetrics: true}`), so none of the v1.24.0 breaking changes apply: the `api/prometheus/v1` and `exp/api/remote` signature changes are in packages we do not import, and we never set the deprecated `model.NameValidationScheme` global. The new minimum Go version (1.25) is already satisfied by the pinned go1.26.4 toolchain. The bump picks up two upstream fixes relevant to the `/metrics` endpoint: `promhttp` no longer panics on requests with a nil URL (v1.24.1), and `Gather()` now recovers from collector panics and returns an error instead of crashing the process. Transitive upgrades pulled in by MVS: `prometheus/common` v0.67.5 → v0.70.1, `prometheus/procfs` v0.20.1 → v0.21.1, `klauspost/compress` v1.18.6 → v1.19.1, and the `golang.org/x/{crypto,mod,net,sync,sys,term,text,tools}` set. All Apache-2.0 or BSD-3-Clause licensed. No source changes required.

- **chore(#1425): batch outstanding dependency updates (supersedes Dependabot PRs #1408, #1410, #1411, #1415, #1416, #1419).** Three Go module bumps and three CI action bumps, each audited against the exact call sites and inputs VibeWarden uses:
  - `github.com/redis/go-redis/v9` v9.20.1 → v9.21.0 (main module). Upstream declares the release a drop-in replacement for 9.20.x with no breaking changes; the additions (`GetToBuffer`/`SetFromBuffer`, the `XTrimLimitDisabled` sentinel, bounded PubSub health-check timeouts) touch APIs we do not call. Our surface is limited to `redis.NewScript` + `Script.Run(...).Int64Slice()` (`internal/adapters/ratelimit/redis_adapter.go`), `redis.Cmdable`, and `redis.ParseURL`/`redis.Options`/`redis.NewClient` (`internal/plugins/ratelimit/plugin.go`), all unchanged.
  - `github.com/moby/moby/api` v1.54.2 → v1.55.0 (main module). The 1.55.0 changelog is purely additive at the HTTP-API level (per-device blkio settings on `POST /containers/{id}/update`, the new `GET /images/{name}/attestations` endpoint); the only types we use are `container.HostConfig` and `mount.Mount`/`mount.TypeBind` in `test/integration/multisite_test.go`, which are unaffected.
  - `modernc.org/sqlite` v1.52.0 → v1.55.0 (`examples/demo-app` module), carrying `modernc.org/libc` v1.72.3 → v1.74.1 and `golang.org/x/sys` v0.42.0 → v0.46.0. The demo app only uses the driver through `database/sql` (`sql.Open("sqlite", ...)`), so there is no direct API surface. No new module paths entered either `go.sum`, so no new licenses needed review.
  - `actions/checkout` v6 → v7, `actions/setup-go` v6 → v7, `actions/setup-python` v6 → v7 across all five workflows. checkout v7's behavioral change (blocking fork-PR checkout under `pull_request_target`/`workflow_run`) does not apply — no workflow in this repo uses either trigger — and the only input we pass is `fetch-depth`. setup-go v7 is an ESM/dependency migration with no input changes; we pass `go-version`, `go-version-file`, and `cache`. setup-python v7 removes the `pip-install` input, which we never set; we pass only `python-version`.

### Fixed

- **fix(#1439): sync `llms-full.txt` with `vibewarden.reference.yaml` and the config structs — six audited drift findings in one pass.** `llms-full.txt` is the file AI agents load as their primary config reference, so every gap between it and the code produces a config that either omits valid options or fails `vibew validate`.
  - **#1327 — `webhooks.signature_verification.paths` field names.** The entry schema documented `secret: ${STRIPE_WEBHOOK_SECRET}`, but `WebhookSignaturePathConfig` (`internal/config/webhooks.go`) declares `secret_env_var` and takes a **bare** env-var name. It also invented two fields that exist nowhere in the code — `algorithm` and `tolerance` — which the strict loader rejects as unknown keys. Corrected the table and both examples, added a `provider: generic` example (the only provider for which `header` is meaningful), and stated explicitly that no algorithm/tolerance knob exists (generic is HMAC-SHA256 hex over the raw body).
  - **#1326 — seven sections present in `vibewarden.reference.yaml` but absent from `llms-full.txt`.** Added `compression`, `response_headers`, `input_validation`, `error_pages`, `maintenance`, `tls.cert_monitoring`, and `log.access_log`, each with field/type/default tables verified against the Go structs and `setDefaults()` rather than against other docs. The `tls` table also gained `email`, `acme_ca`, and `skip_rate_limit_check`, and the provider list now names all six accepted values.
  - **#1280 — `telemetry.traces.enabled`.** Verified rather than changed: the key is real (`TracesConfig` in `internal/config/telemetry.go`, wired in `internal/adapters/otel/provider.go`), so `llms-full.txt` was right and the reference YAML was the side with the gap — already closed by #1373. Both files now agree with the code; no edit required.
  - **#1278 — `waf.acknowledge_log_mode`.** Added to the WAF reference block, together with the exact condition under which the `vibew validate` check fires (`waf.mode` is literally `"log"` **and** a `vibewarden.production.yaml` exists) and the fact that `log` is an accepted alias for `detect`.
  - **#1277 — `GET /_vibewarden/me` missing from the generated `AGENTS-VIBEWARDEN.md`.** The paragraph was documented in `docs/examples/AGENTS-VIBEWARDEN.md` but not in `internal/cli/templates/agents/agents-vibewarden.md.tmpl`, so the file `vibew init` actually writes never mentioned the endpoint — frontend agents fell back to reading `X-User-*` headers, which is awkward from a browser. Added to the template.
  - **#1275 — Step 9 rsync guidance.** The VPS walkthrough used a tar pipe in Step 7 and rsync in Step 9 with no explanation, leaving agents unsure which is authoritative. Step 9 now states the actual invariant (both are dotfile-safe, which is the hard requirement because the bundle contains `.env` and `scp -r bundle/*` silently drops it), notes rsync's delta transfer as the reason it is preferred for redeploys, and gives the tar pipe as the fallback for hosts without rsync. The rsync arguments are now single-quoted to match the surrounding `ssh` lines.

  Two further defects were found while verifying the above against the code, and are fixed here because both mislead readers of the files this issue is about:
  - **`vibewarden.reference.yaml` documented a key that does not exist.** `social_providers` was nested under `kratos:`, but the field lives on `AuthConfig` as `auth.social_providers`. The reference file — advertised as documenting "EVERY supported option" — therefore did not itself pass `LoadStrict`: `vibew validate` rejects `kratos.social_providers` as an unknown key, so anyone copying that block got a config they could not bundle. The block moved to `auth:` and was rewritten from a list of bare provider names to the object form the struct actually requires (`provider` + `client_id` + `client_secret`, plus `team_id`/`key_id` for Apple and `id`/`issuer_url` for generic OIDC). `docs/social-login.md` carried the same wrong block and the same incorrect claim that credentials live only in `kratos.yml`; both are corrected — `vibew generate` renders these entries into the generated `kratos.yml` and writes the matching claim mappers.
  - **`llms-full.txt` contradicted itself on social login**, documenting the `auth.social_providers` fields and then stating that social login is configured in `kratos.yml` and "not vibewarden.yaml". Replaced with the actual relationship between the two files.

  Three regression guards were added so this class of drift fails the build instead of reaching users: `TestReferenceYAML_PassesStrictLoader` runs `vibewarden.reference.yaml` through the same `LoadStrict` path as `vibew validate` (the pre-existing test used `LoadRaw`, which tolerates unknown keys and is why the bad key survived); `TestLLMSFullTxt_CoversEveryReferenceSection` asserts every top-level and second-level key in the reference YAML is discoverable in `llms-full.txt` (one-directional, with a documented skip for the deprecated `metrics:` section); and `TestAgentsVibewardenTemplate_SidecarHeadersMatchCanonicalExample` pins the rendered template's "Sidecar-injected headers" section byte-for-byte against `docs/examples/AGENTS-VIBEWARDEN.md`.

- **fix(#1339): stop the sidecar spamming `failed to upload metrics` on every OTLP export interval.** In dev mode the `observability` compose profile is off, so `otel-collector` is not running and every OTLP push failed with `dial tcp: lookup otel-collector ... no such host`. The OTel SDK routes background export failures to `otel.Handle`, whose default handler writes to the stdlib `log` package — which Caddy redirects into its own logger at **info** level, producing one noise line per interval (~every 30s) and burying real errors in `vibew logs vibewarden`. The metrics plugin now installs a slog-backed global OTel error handler (`internal/adapters/otel/errorhandler.go`) before any exporter starts: the first occurrence of each distinct error message is logged once at `warn` — so a genuinely misconfigured collector is still visible — and every later occurrence of that message is demoted to `debug` with a `repeat_count` attribute. Dedup state is kept per message in a bounded table, not just for the previous message, because the generated `docker-compose.yml` enables the metric and log OTLP exporters together: their two export loops fail on different intervals and interleave, so single-slot dedup would treat every alternation as new and warn forever. This covers metric, trace and log export failures alike, since all of them funnel through the same global handler.

- **fix(#1338): correct the stale service names in `vibew logs --help` and `vibew dev --help`.** The logs help advertised `postgres` as a default-stack service, but the generated `docker-compose.yml` names the Kratos database `kratos-db` — an agent following the help text ran `vibew logs postgres` and got an "unknown service" dead end. The list now matches the compose template exactly (`vibewarden`, `app`, `kratos`, `kratos-migrate`, `kratos-db`, `seed-users`, `openbao`, `seed-secrets`, `redis`), annotates each entry with the `vibewarden.yaml` condition that emits it, and points at `vibew obs` for the observability services. The `seed-users` entry names the real opt-in key `auth.seed_demo_users` (there is no `auth.users` key — the strict loader rejects it) and states the actual condition: the container is emitted for every locally managed Kratos stack, while only the mounted seeding script is gated on the flag. `vibew dev --help` now gives the compose service name alongside each baseline component instead of the bare product name "PostgreSQL" and marks `kratos`/`kratos-db` as conditional on `auth.mode: kratos`, since a default `vibew init` scaffold has no `auth:` block. The two `vibew logs postgres` examples in `docs/troubleshooting.md` were corrected to `vibew logs kratos-db`, and the `--rebuild --volumes` descriptions in `docs/troubleshooting.md` and `llms-full.txt` now say "kratos-db data" instead of "Postgres data". A new artifact test (`internal/cli/cmd/help_service_names_test.go`) parses the service names out of the rendered help text and asserts every one of them is declared in `internal/config/templates/docker-compose.yml.tmpl`, so this class of drift now fails the build instead of reaching users.

- **fix(#1337): stop `vibew status` reporting FAIL for a healthy Kratos when `kratos.admin_url` is a container-internal hostname.** The bundled config addresses Kratos by its Docker Compose service name (`http://kratos:4434`), which resolves only inside the compose network — so the host-side probe in `vibew status` always failed with `FAIL Auth (Kratos) unreachable (http://kratos:4434)` even when `vibew probe` reported the stack healthy. Since the generated `docker-compose.yml` publishes the Kratos admin port on the host, the status check now rewrites such addresses to the equivalent `127.0.0.1:<port>` before probing, and labels the row with `(published port for container-internal kratos:4434)` so the shown URL is not mistaken for the configured one. Only bare single-label hostnames are rewritten: loopback addresses, IP literals, and dotted FQDNs (external Kratos deployments) are still probed exactly as configured, so a genuinely unreachable instance still reports FAIL.

- **fix(#1341): drop `app.build` from the bundled `vibewarden.yaml` when `app.image` is set.** `vibew bundle` deep-merges `vibewarden.production.yaml` onto `vibewarden.yaml`, so a base config with `app.build: .` (dev mode) plus a production override with `app.image: ghcr.io/org/app:latest` produced a bundle whose config carried both keys. A build context is meaningless on the remote host — no source code is shipped — and having both left readers (humans and AI agents) guessing which field wins. `buildMergedConfigYAML` now calls the new `ResolveProdAppBuild`, which removes `app.build` from the merged map whenever `app.image` is a non-empty value; the production image and all sibling `app.*` keys are preserved verbatim. When no image is configured, `app.build` is left untouched — it is then the only description of how the image is produced. Applies to both single-site and multi-site bundles; the generated `docker-compose.yml` is unchanged (it already used `image:`).

- **fix(#1425): add QEMU/binfmt setup to the GoReleaser snapshot dry-run workflow.** `.github/workflows/release-dryrun.yml` ran `goreleaser release --snapshot` on an amd64 runner without `docker/setup-qemu-action`, so the `linux/arm64` image build could not execute the arm64 `alpine` base image: the `RUN apk upgrade` layer in `Dockerfile.goreleaser` failed with `exec /bin/sh: exec format error`. The check had therefore failed on every run since it was introduced — it only triggers on PRs that touch `.goreleaser.yml`, `Dockerfile.goreleaser`, the wrapper scripts, or the two release workflows, so the breakage stayed latent between such PRs. Added the `Set up QEMU` and `Set up Docker Buildx` steps that `release.yml` already had, so the dry-run now exercises the same multi-arch build path as a real release.

- **fix(#1421): remove data race between the config-watcher debounce timer and channel close.** `fsnotify.Watcher.Watch` ran its `time.AfterFunc` debounce callback with a `select` over `<-done` and `ch <- struct{}{}`. When both cases were ready Go picks one at random, so the `done` guard did not stop a late send racing the watch goroutine's `defer close(ch)` — `go test -race` reported the write/read conflict (and a real run could panic with "send on closed channel"). The callback now only signals an internal buffered `fired` channel that is never closed; the watch goroutine is the sole sender on and closer of `ch`, so the race is structurally impossible. Pending timers are stopped on shutdown via `defer`. A new `TestWatcher_CancelDuringDebounce` stress test cancels the context exactly at the debounce deadline over 50 iterations and reproduces the old race reliably under `-race`.

- **fix(#1393): close admin-API auth bypass and sidecar crash-loop when `admin.enabled: true`.** Two independent bugs existed:
  1. **Admin-API auth bypass (security):** The `/_vibewarden/admin/*` dedicated route in the Caddy config had only `[reverse_proxy]` in its handle chain — no `vibewarden_admin_auth` gate. Caddy evaluates routes top-to-bottom and stops at the first match; the auth handler in the catch-all chain never ran for admin paths. Every request to `/_vibewarden/admin/users` (and all other admin data routes) was proxied to the internal server regardless of the `X-Admin-Key` header value. Fixed by inlining `vibewarden_admin_auth` as the **first** handler in `buildAdminRoute` (before `reverse_proxy`), making the gate run in-path.
  2. **Sidecar crash-loop:** `usermgmt.Plugin.ContributeCaddyHandlers()` emitted a handler map with `"handler":"admin_auth"` — the wrong Caddy module name (the registered name is `"vibewarden_admin_auth"`). Caddy's `caddy.Load` rejected the unknown module name and crashed on startup whenever `admin.enabled: true`. The plugin's divergent route and handler contributions were removed; the canonical routes + gate are now built once by the caddy adapter (`config_routes.go:buildAdminRoute` and `buildConfigRoute`). `ConfigPath` (`/_vibewarden/config/`) was also missing from the handler serialisation — fixed in `buildAdminAuthHandlerJSON`.

  The config hot-reload endpoints (`POST /_vibewarden/config/reload`, `GET /_vibewarden/config`) are served by the internal admin server and now have their own canonical Caddy route with the same inlined `vibewarden_admin_auth` gate, proxying to the internal admin server. The route matches both the `/_vibewarden/config/*` subtree and the exact no-slash `/_vibewarden/config` inspection path; the middleware's config-path matcher was reconciled so the no-slash GET is also token-gated (previously it would have passed the bare prefix check tokenless). Integration tests confirm 401-without-token / 200-with-token end-to-end through a running Caddy instance for both the admin and config routes, and a clean-start test guards against the crash-loop regression.

### Fixed

- **fix(#1279): eliminate ordering dependency in per-user rate limiting (OWASP A04 hardening).** `RateLimitMiddleware` previously resolved the authenticated user ID exclusively from the `X-User-Id` request header, which is injected by `IdentityHeadersMiddleware`. In the standalone `net/http` wiring path, if `RateLimitMiddleware` ran before `IdentityHeadersMiddleware` the header was absent and per-user limiting was silently skipped — authenticated users fell through to per-IP limits only. Fixed by adding a `resolveUserID` helper that prefers the domain `Identity` stored in the request context by `AuthMiddleware` (via `IdentityFromContext`), and falls back to the `X-User-Id` header only when no context identity exists. This eliminates the inter-middleware ordering dependency entirely. The Caddy wiring path (`vibewarden_authentication` at priority 40, `vibewarden_rate_limit` at priority 50) was already ordered correctly and is unaffected. A behavioral regression test asserts that a user exceeding their per-user limit receives 429 even when the `X-User-Id` header has not been set but identity exists in context.

### Security

- **chore(#1427): triage the remaining Dependabot alert backlog; close two `updates:` coverage gaps that suppress Dependabot PRs.** The 20 alerts (8 high / 10 medium / 2 low) reported when this issue was filed were re-enumerated against `GET /repos/vibewarden/vibewarden/dependabot/alerts`. All but one had already been closed by the #1425/#1426 batch bump and the #1400 Next.js 16.3.0 bump — the alert count in the issue predates both merges. The single remaining alert is triaged as follows:
  - **`github.com/google/cel-go` v0.28.1, GHSA-gcjh-h69q-9w9g (medium) — dismissed as not-reachable, no adoptable patch.** cel-go is an indirect dependency with a single consumer: `github.com/caddyserver/caddy/v2` (`go mod why` reports "main module does not need package"; VibeWarden has zero direct cel-go imports). **No patched version is adoptable:** every version in the fixed range (v0.29.0, v0.29.1, v0.29.2, v0.30.0 — all four were built and verified) breaks Caddy v2.11.4's CEL request matcher, which passes `[]interpreter.Interpretable` to `interpreter.NewCall` where cel-go ≥ v0.29.0 now requires `[]interpreter.InterpretableV2` (`modules/caddyhttp/celmatcher.go:506,529`). Caddy v2.11.4 is the latest stable release, so there is no upstream version to move to. **The vulnerable code path is also not reachable:** the advisory requires the `ext.NativeTypes()` extension or the `cel.ParseStructTag()` option to expose unexported struct fields through CEL; Caddy registers only `ext.Strings()`, `ext.Bindings()`, `ext.Lists()` and `ext.Math()` and never enables native-type binding. (Caddy's own `caddy.ParseStructTag` in `modules.go` is an unrelated same-name function for `caddy:` struct tags, not cel-go's option.) Follow-up issue #1429 tracks re-bumping cel-go once Caddy ships a release compatible with v0.29+.

  The issue title's "no PRs filed by Dependabot" also pointed at a systemic gap, and two more instances of it were found in `.github/dependabot.yml`: `examples/node-express` (npm, `express`) and `examples/spring-boot` (maven, `org.springframework.boot`) both appear in the repo dependency graph — so they can raise alerts — but had no `updates:` entry, so Dependabot could never open an update PR for either. This is the identical failure mode that let `examples/nextjs` drift 13 advisories behind before #1400 added its entry. Both ecosystems are now registered on the same weekly Monday schedule as the rest. No product code or dependency versions changed.

- **fix(#1400): bump `examples/nextjs` to Next.js 16.3.0 — clears 13 open Dependabot alerts (8 high).** The Next.js example app shipped `next@^15.2.4` (lockfile resolved 15.5.15) and, transitively, `postcss` 8.4.31, exposing CVE-2026-44573/44574/44575/44578/44579/45109 and GHSA-8h8q-6873-q5fj (high), CVE-2026-44576/44577/44580/44581/44582 (medium/low), and CVE-2026-41305 (postcss). Staying on the 15.5.x line would have fixed only the `next` advisories: every 15.5.x release — including the current 15.5.22 — pins `postcss` to exactly `8.4.31`, so clearing CVE-2026-41305 there would have required an artificial `overrides` block in `package.json`. Next.js 16.3.0 (current `latest`) pins `postcss` 8.5.23 natively, so a single major bump clears all 13 advisories with no override hack and keeps the example on the latest stable release per the dependency policy. `react`/`react-dom` moved to 19.2.8 alongside. The example's surface is a root layout, one page, and three App Router route handlers using only `next/server`'s `NextResponse.json` — none of it touches a Next.js 16 breaking change. Verified locally: `npm audit` reports 0 vulnerabilities, `next build` succeeds, `output: 'standalone'` still emits `.next/standalone/server.js` (so `examples/nextjs/Dockerfile` is unchanged and still correct), and the built standalone server serves `/`, `/api/health`, and `/api/protected` (including `X-User-*` header pass-through) correctly. `node:22-alpine` in the Dockerfile satisfies Next 16's `engines: node >= 20.9.0`. Also added an `npm` ecosystem entry for `/examples/nextjs` to `.github/dependabot.yml` — its absence is why Dependabot only ever raised alerts and never opened update PRs for this directory, which is how the app drifted 13 advisories behind. No product code affected.

- **fix(#1421): bump `google.golang.org/grpc` to v1.82.1, `golang.org/x/text` to v0.39.0, and the Go toolchain to go1.26.5.** All three bumps clear currently-red repo-wide CI gates that block every merge: govulncheck flags `google.golang.org/grpc` v1.81.1 (indirect, pulled in via the OpenTelemetry OTLP exporters), Trivy flags the go1.26.4 standard library, and both `Go Vulnerability Check` and `Trivy Vulnerability Scan` flag `golang.org/x/text` v0.37.0 (GO-2026-5970 / CVE-2026-56852, HIGH — infinite loop in `norm.Iter`, fixed in v0.39.0). The `x/text` finding is reported as **called**, reached from `caddy.Adapter.Reload` (`internal/adapters/caddy/adapter.go`) and `postgres.NewAuditAdapter` (`internal/adapters/postgres/audit.go`), so it could not be waived as unreachable. `go mod tidy` carried the usual coupled `golang.org/x` module-graph bumps along with it (`crypto` v0.53.0, `mod` v0.37.0, `net` v0.56.0, `sync` v0.21.0, `tools` v0.47.0). Pinned `toolchain go1.26.5` in `go.mod`, `golang:1.26.5-alpine` in `Dockerfile`, and `go-version: "1.26.5"` in all CI workflows, keeping the toolchain single-sourced as in the go1.26.4 bump. No API changes.

- **fix(#1276): add `health.expose_version` to suppress version fingerprinting on `/_vibewarden/health` (OWASP A05).** The health endpoint always returned the running binary version string in its JSON body, enabling targeted CVE exploitation by giving attackers the exact sidecar version. A new `health.expose_version` config field (default `true` — no behavior change for existing deployments) allows operators to set `expose_version: false` to omit the `"version"` key entirely from the response. Port-ownership detection (`vibew doctor`) is decoupled from the version string: a stable `X-Vibewarden: 1` response header is now always emitted by the health handler regardless of `expose_version`, and `port_owner.go` checks that header first (with the old body-prefix as a backward-compatible fallback for sidecars predating this fix). No dependency changes; no breaking changes.

- **fix(#1274): extend symlink-containment check to `FileSystemStalenessWalker` (OWASP A01).** PR #1223 added a check to `computeInputDigest` (`input_digest.go`) that resolves symlink targets and skips any that escape the project root. The same escape path existed in `FileSystemStalenessWalker.NewestMTime` (`staleness.go`): a symlink inside the project pointing outside (e.g. to `/var/log`) caused the walker to count the symlink's own mtime, which could produce a spurious always-stale signal in `vibew dev`. The fix applies the identical `filepath.EvalSymlinks` + separator-terminated prefix check (`resolved == absRoot || strings.HasPrefix(resolved, absRoot+string(os.PathSeparator))`) to the staleness walker, resolving the root once outside the walk for efficiency. Escaping symlinks are skipped and debug-logged; in-root symlinks are unaffected. Completes the #1223 symlink-containment fix across both bundle walkers.

- **fix(#1281): reject path-traversal and encoded-slash injection in `secret://` URIs (OWASP A03).** Three coordinated hardening changes:
  1. **`ParseURI` (`internal/domain/secret/uri.go`)** — now rejects URIs containing `..` path segments, a leading `/` (absolute paths), or any percent character (`%`). Rejecting `%` outright blocks `%2F`/`%2f` *and* the double-encoded `%252F` (which an HTTP client decodes back to `%2F` and then to `/`); legitimate secret paths never need percent-encoding. Segment-based checking via `strings.Split` ensures a key legitimately named `a..b` is accepted while the traversal segment `..` alone is not. This closes the primary injection vector: `secret://../sys/mounts/secret/key` could previously reach unintended OpenBao API paths.
  2. **`List` (`internal/adapters/builtin/store.go`)** — replaces bare `strings.HasPrefix(path, prefix)` with `path == prefix || strings.HasPrefix(path, prefix+"/")`. The old check matched `"auth-evil"` for prefix `"auth"`. (The builtin store is an in-memory encrypted map, so this is an information-disclosure correctness fix — sibling keys leaking into `List` results — not a filesystem/HTTP traversal risk; it is included here because it is the same prefix-confusion class as the traversal bug.)
  3. **`validateSecretPath` (`internal/adapters/openbao/adapter.go`)** — new unexported helper enforces the same rules (`..` segments, leading `/`, any `%`) and is called at the top of `Get`, `Put`, `Delete`, `List`, and `GetMetadata`. Defense-in-depth: blocks traversal even when a path reaches the adapter without going through `ParseURI`.

- **fix(#805): bump `testcontainers-go` to v0.43.0 — stop compiling vulnerable `github.com/docker/docker` (CVE-2026-34040, CVE-2026-33997).** testcontainers-go v0.43.0 migrated off `github.com/docker/docker` onto the new modular `github.com/moby/moby/api` + `github.com/moby/moby/client` packages, so no `docker/docker` package is compiled into any VibeWarden binary or test binary anymore (`go mod why github.com/docker/docker` reports "main module does not need package"). This is defense-in-depth: it removes the only path that pulled the high-severity (CVE-2026-34040) and medium-severity (CVE-2026-33997) AuthZ-plugin code into a compiled artifact. `github.com/docker/docker v28.5.2+incompatible` itself **remains** in the module graph as an `// indirect` requirement — it is pulled in by `golang-migrate` (already latest, v4.19.1) and cannot be removed; it also cannot be upgraded out of the advisory range (`< 29.3.1`) because no patched `docker/docker` is published to the Go proxy (the fix exists only under the new `github.com/moby/moby/v2` module path). The two Dependabot alerts are therefore dismissed as not-reachable (test-tooling transitive, vulnerable code not compiled, no fix available). Production risk was always zero (no Docker daemon at runtime). `github.com/moby/moby` is Apache-2.0 licensed.

- **Bump Go toolchain to go1.26.4 (GO-2026-5037, GO-2026-5039).** Both vulnerabilities affect the Go standard library and are fixed in go1.26.4. GO-2026-5037 is an inefficient candidate hostname parsing bug in `crypto/x509` (reachable via TLS dialing and certificate verification). GO-2026-5039 is an arbitrary-input inclusion bug in `net/textproto` (reachable via HTTP response reading in the OpenBao adapter). Pinned `toolchain go1.26.4` in `go.mod`, `golang:1.26.4-alpine` in `Dockerfile`, and `go-version: "1.26.4"` in all CI workflows. Unblocks the repo-wide Trivy and govulncheck CI gates.

- **Upgrade Alpine OpenSSL to >=3.5.7-r0 (CVE-2026-45447).** The runtime image shipped `libcrypto3`/`libssl3` 3.5.6-r0 from the `alpine:3.23` base, which Trivy flags HIGH for an OpenSSL heap use-after-free in `PKCS7_verify()`. Floored both packages at `3.5.7-r0` in `Dockerfile` and `Dockerfile.goreleaser`; the explicit version floor also busts the stale GHA `apk upgrade` build-cache layer that kept the vulnerable version. This was the second half of the repo-wide Trivy image-scan failure blocking all PRs.

## [v0.20.1] — 2026-06-06

Theme: patch — pin the sidecar image to the CLI version (ADR-106), closing the silent CLI↔sidecar version-skew gap surfaced by the v0.20.0 release smoke test (#1385).

### Fixed

- **fix(#1385): pin sidecar image to CLI version in generated compose files (ADR-106).** The generated `docker-compose.yml` (from `vibew dev`, `vibew generate`, `vibew obs up`) and the sidecar compose inside a `vibew bundle` artifact both hardcoded `image: ghcr.io/vibewarden/vibewarden:latest` with no `pull_policy`, causing silent CLI↔sidecar version skew when a stale local `:latest` layer was cached. Release builds (goreleaser sets `main.version` without the leading `v`, matching the image tag verbatim) now emit `image: ghcr.io/vibewarden/vibewarden:<version>` with no `pull_policy` (pinned immutable tag — airgap-friendly). Dev/source builds emit `image: ghcr.io/vibewarden/vibewarden:latest` + `pull_policy: always`. The version is threaded from `main.version` → `NewRootCmd` → the four compose-rendering subcommand constructors; image ref computed in `config.SidecarImageRef`; templates only interpolate.

## [v0.20.0] — 2026-06-05

Theme: `vibew version` subcommand + 2026-06-04 docs/code drift audit. Adds the `vibew version` subcommand (#1340); fixes the OpenBao-with-`builtin`-store bug (#1369) and canonicalizes the v1 event schema with a real drift-guard test (#1368); bumps `x/net` and `x/crypto` for two HIGH-severity CVEs; and resolves nine docs/code drift findings (#1370, #1371, #1372, #1373, #1374, #1382) from a full architect/PM/writer audit.

### Added

- **feat(#1340): `vibew version` subcommand.** `vibew version` now works as a proper cobra subcommand and produces output identical to `vibew --version` (`vibew <version>\n`). Follows the convention of standard CLI tools (docker, kubectl, gh). Both invocations share a single version source in the root command.

### Security

- **Bump `golang.org/x/net` to v0.55.0 (GO-2026-5026) and `golang.org/x/crypto` to v0.52.0 (GO-2026-5018) — both HIGH-severity CVEs were reachable from our code.**

### Fixed

- **fix(#1374): correct three CLI help-text / plugin-catalog drift findings (W3, P12, P13).**
  - **W3:** Removed `Mailslurper (email sink)` from `vibew dev` help and `mailslurper  local email sink` from `vibew logs` service list. No mail container is generated by the compose template; the entry caused `vibew logs mailslurper` to match nothing.
  - **P12:** Updated `vibew add admin` and `vibew add metrics` help to reference `https://localhost:8443/_vibewarden/admin/` and `https://localhost:8443/_vibewarden/metrics` respectively. Default port is 8443 (`internal/config/config.go:307`); admin path is `/_vibewarden/admin/` (`internal/middleware/admin_auth.go`); metrics path is `/_vibewarden/metrics` (`internal/middleware/metrics.go`).
  - **P13:** Expanded the `store` field description in the rate-limiting plugin catalog entry from "memory (default)" to "memory (default) or redis (distributed, requires Redis server)". `internal/plugins/ratelimit/config.go` accepts both values.

- **fix(#1369): OpenBao container and seed-secrets job are no longer generated when `secrets.store` is `builtin` (or unset).** The compose template previously guarded all OpenBao infrastructure on `.Secrets.Enabled`, so users who set `secrets.enabled: true` with the default `store: builtin` (a self-contained encrypted file store) got an unwanted OpenBao container. The guard is now `UsesOpenBao` (enabled AND store == "openbao"). The `EgressNoProxy` helper is fixed to match. Existing `store: openbao` users are unaffected. Also gates the two on-disk OpenBao-only files (`openbao/config.hcl`, `seed-secrets.sh`) on `UsesOpenBao()` — with `store:builtin` these files were written to the bundle with no service to consume them.

- **fix(#1368): delete `internal/schema/v1/event.json` (dead data) and add a real drift-guard test.** The internal copy was a stale 662-line subset (14 event types) of the canonical 2370-line `schema/v1/event.json` (47 constrained event types). No Go code, build script, or `//go:embed` directive read it — it was pure dead data. A false doc comment in `internal/schema/v1/schema_test.go` claimed the test "mirrors" the file, but no file comparison existed, making divergence undetectable. Fixed: deleted the internal duplicate; corrected the misleading doc comment to accurately describe the hand-encoded pattern check; repointed `docs/schema-evolution.md` to the canonical path; added `TestSchemaCoversAllEventTypes` to `schema/v1/schema_validate_test.go` which constructs a payload-violating instance for each of the 47 constrained event types and asserts the schema rejects it — this test fails if any if/then branch is removed from the canonical file.

- **docs(#1382): fix observability port drift and demo-app Mailslurper claim.**
  - **O1:** Corrected four occurrences of `localhost:8080` in `docs/observability.md` to `localhost:8443` (the real default `server.port`, `internal/config/config.go:307`). Reworked the Architecture mermaid diagram: VibeWarden now shows `:8443` and the Prometheus scrape arrow now points at `otel-collector:8889` — the actual target from `internal/config/templates/observability/prometheus.yml.tmpl` — with an added OTLP push edge from VibeWarden to the collector. The troubleshooting section was updated to name the correct scrape target (`otel-collector:8889`) and fix the Prometheus targets page reference.
  - **O2:** Removed the false Mailslurper claim from `examples/demo-app/README.md:263`. The generated compose (`examples/demo-app/.vibewarden/generated/docker-compose.yml`) has no mail container; replaced with accurate behavior note.

### Documentation

- **docs(#1372): fix three docs/code drift findings in `docs/index.md`, `README.md`, and `CHANGELOG.md` (audit P5, P7, P8).**
  - **P5:** Secrets feature row in `docs/index.md` now reads "Built-in AES-256-GCM store (default) or OpenBao" — the default store is built-in (`internal/plugins/secrets/plugin.go:99`: `cfg.Store = "builtin"`), not OpenBao. Also updated the Comparison table (line 129) and the CLI table description for `vibew secret get` (line 152) to drop the OpenBao-only framing.
  - **P7:** Removed non-existent `--profile demo` compose profile reference from `docs/index.md:81` and the historical `CHANGELOG.md` v0.17-era entry. Only the `observability` profile exists in `docker-compose.yml.tmpl`; the demo app starts via `vibew dev`.
  - **P8:** Added `vibew add waf [--mode block|detect]` to CLI tables in both `README.md` and `docs/index.md`. Flag verified from `internal/cli/cmd/add_waf.go:59`: `cmd.Flags().StringVar(&mode, "mode", "detect", ...)`.

- **docs(#1370): fix four docs/code drift findings in `docs/architecture.md` and `docs/ai-log-schema.md`.**
  - **A1:** Replaced the fabricated event-type table in `docs/architecture.md` (8 of 9 names were invented: `request.completed`, `auth.allowed`, `auth.blocked`, `rate_limit.blocked`, `waf.detected`, `waf.blocked`, `secret.injected`, `secret.fetch_failed`, `upstream.error`) with the real names emitted by `internal/domain/events/events.go`. Fixed the inline example event to use a canonical `auth.success` envelope (`severity`/`category`/`timestamp` instead of `level`/`time`).
  - **A2:** Fixed `upstream.health_changed` state progression in `docs/ai-log-schema.md` from the incorrect `unknown → ok → failing` to the correct `unknown → healthy → unhealthy` (matching `internal/domain/health/health.go` and `schema/v1/event.json`).
  - **A5:** Moved the Fleet plugin row out of the "Available plugins" table in `docs/architecture.md` into a clearly-labelled "Planned / Pro-tier (not yet implemented)" note. Fleet is a locked-decision roadmap item with no implementation in `internal/plugins/`.
  - **A6:** Corrected the directory layout in `docs/architecture.md` — replaced non-existent `adapters/redis/` with `adapters/ratelimit/` (the actual location of the Redis rate-limit store: `internal/adapters/ratelimit/redis_adapter.go`).

### Documentation

- **docs(#1373): document three previously undocumented config keys (`telemetry.traces.enabled`, `egress.routes[].mtls`, `egress.routes[].prompt_injection`).**
  - **P9:** Added `telemetry.traces:` subsection to `vibewarden.reference.yaml` with `enabled: false` default. Added `v.SetDefault("telemetry.traces.enabled", false)` to `setDefaults()` so users without a `telemetry:` block get the opt-in default. Added `TestSetDefaults_EmptyYAML` assertion to pin it.
  - **P10:** Added `mtls:` and `prompt_injection:` subsections to the `egress.routes` example block in `vibewarden.reference.yaml`. All keys derived from `EgressMTLSConfig` and `EgressPromptInjectionConfig` mapstructure tags — strict-loader valid.
  - **P11:** Added `### Prompt Injection Detection` section to `docs/egress.md` with YAML example, field table, and link to the `llm.prompt_injection_blocked` event schema in `docs/ai-log-schema.md`.

### Changed

- chore(lint): allow G124 in test files; reflect.Ptr → reflect.Pointer in internal/config

### Documentation

- **fix(#1371): remove phantom `NameGrafana` domain constant and fix plugin-activation docs.** Grafana is a Docker Compose service in the `observability` profile, not a plugin. The unused `NameGrafana = "grafana"` constant has been removed from `internal/domain/plugin/names.go`. The `CLAUDE.md` "Plugin model" section and `names.go` godoc now describe the real flat top-level key activation model (no `plugins:` wrapper — the strict loader rejects unknown top-level keys). `internal/plugins/usermgmt/config.go` godoc now names the actual source keys (`admin.enabled`, `admin.token`, `kratos.admin_url`, `database.url`). `NameFleet` kept as reserved roadmap placeholder per locked decision. ADR-105. Also fixed residual `plugins:` wrapper drift in `docs/identity-providers.md` and `docs/websockets.md` runnable examples — both now use real flat top-level keys (`admin:`, `database:`, `rate_limit:`) that pass `vibew validate`.

## [v0.19.0] — 2026-05-07

Theme: audit-driven stabilization. Closes the 2026-05-03 cross-cutting audit (15 critical+high findings) plus 8 follow-up bugs surfaced by 4 smoke tests against demo.vibewarden.dev. Two breaking changes — see Migration below.

### Fixed

- **fix(#1353): demo-app — derive `tls_enabled` from `X-Forwarded-Proto` header instead of `VIBEWARDEN_PROFILE` env var.** Previously the demo's `/profile` endpoint reported `tls_enabled: false` even when vibewarden was serving HTTPS (both `vibew dev` self-signed and prod Let's Encrypt). Profile is the wrong axis — TLS is enabled by default in all profiles; only disabled when an external terminator (Cloudflare, ALB) handles it. Now derived from the standard reverse-proxy header. Misleading "Start with VIBEWARDEN_PROFILE=tls" hint text removed.
- **fix(#1351): OpenBao prod init+unseal — five follow-up bugs found in smoke test #3.** The wave-5 #1345 fix shipped a structurally correct init+unseal flow but five compounding implementation bugs prevented it from running on a real Hetzner deploy: (1) `VIBEWARDEN_PROFILE` was missing from generated `.env`, so seed-secrets skipped its prod branch entirely; (2) preserved `.env` retained deprecated `OPENBAO_DEV_ROOT_TOKEN` on re-runs; (3) OpenBao storage path was `/openbao/data` (root-owned named volume) instead of `/openbao/file` (image's pre-configured path); (4) busybox `cp` doesn't overwrite bind-mounted `.credentials` files; (5) JSON parser of `bao operator init -format=json` used `grep -A1` which broke on pretty-printed multi-line JSON. All five fixed; smoke test #3 confirms full happy path on demo.vibewarden.dev with login working.
- **fix(#1345): bundle — OpenBao prod auto-init+unseal via seed-secrets, HTTP healthcheck.** Previously fresh prod deploys hung forever: `bao status` exits 2 when uninitialized, blocking the docker-compose healthcheck and the seed-secrets wait loop, while the generated root token was never registered with OpenBao in prod mode. Now seed-secrets owns init+unseal; healthcheck uses `/v1/sys/health?uninitcode=200&sealedcode=200` to accept transient states. ADR-104.
- **fix(#1346): bundle — `seed-users.sh` now written with 0755 permissions (was 0750).** The wave-4 fix #1335 generated the script with `rwxr-x---` permissions, breaking execution by the `curlimages/curl` container (UID 100, not in owner group). Now world-readable+executable (`rwxr-xr-x`). The script carries no secrets at write-time (all credentials are env-injected at run-time), so world-readable in the bundle is safe. New artifact test `TestGenerate_SeedUsersFile_Permissions` pins the mode to prevent regression.
- **fix(#1335): bundle — include `seed-users.sh` in bundle output AND use relative volume path.** Previously bundle generated by macOS produced a docker-compose.yml with a hardcoded `/var/folders/.../T/scripts/seed-users.sh` path AND omitted the script file from the bundle. Both bugs broke Kratos-enabled deploys on Linux. Now `seed-users.sh` ships in `bundle/scripts/` and the compose volume references `./scripts/seed-users.sh:/seed-users.sh:ro`. Surfaced by the v0.19 smoke test on demo.vibewarden.dev.
- **fix(#1334): bundle — remove `disable_mlock = false` from generated `openbao/config.hcl`.** OpenBao 2.2.0+ rejects this directive ("OpenBao has dropped support for mlock"). Every Linux deploy with `secrets.provider: openbao` (i.e., every default deploy) failed at startup. Surfaced by the v0.19 smoke test on demo.vibewarden.dev (Hetzner).
- **fix(#1336): `vibew add tls` now writes `profile: prod` + `deploy:` scaffolding into the generated production override.** Previously the generated `vibewarden.production.yaml` contained only `server.port` and `tls.*` fields. Operators who ran `vibew bundle` next received SSH commands with bracketed `<your-ssh-user>@<your-ssh-host>` placeholders that copy-paste verbatim into auth failure — violating the cross-LLM literal-vs-template clarity rule (v0.18.4 retro). Now `vibew add tls` always upserts `profile: prod` and `deploy.target_platform: linux/amd64` into `vibewarden.production.yaml`. A commented-out `# host:` hint is seeded into freshly-created files. Operators only need to fill in `deploy.host` before running `vibew bundle` — all other fields are complete.
- **fix(#1304): cap TLS retry loop at a hard iteration ceiling.** Previously the retry path spun 500K–750K iterations on persistent failure with no cap, observable in the exhaustion test (the `noSleep` test seam removes the natural pacing of `time.Sleep`). New `MaxIterations(budget, poll)` helper returns `floor(budget/poll) + 2` and gates both `runTLSRetry` and the boot-gap loop. Production iteration counts stay in the low tens (30s budget / 2s poll → 17 max). Returns `ErrTLSRetryExhausted` cleanly after the cap is hit.

### Added

- **feat(#1335): new `auth.seed_demo_users: bool` config field (default `false`).** When `true` (and `auth.mode: kratos`, `kratos.external: false`), the bundle generator writes `scripts/seed-users.sh` — a script that seeds demo Kratos identities (`demo@vibewarden.dev`, `alice@vibewarden.dev`) on first deploy. Off by default so greenfield projects never receive demo vibewarden.dev credentials in their Kratos instance. The `examples/demo-app` sets `auth.seed_demo_users: true`; all other projects must opt in explicitly. Never enable in production.
- **feat(#1302): wire `api-key` auth mode into Caddy handler chain.** New Caddy module `http.handlers.api_key_auth` (priority 36) consumes `ports.APIKeyValidator` via `RuntimeServices`. When `auth.mode: api-key` is set, `ContributeCaddyHandlers` returns an `APIKeyHandler` at priority 36 (after secrets/webhooksig at 35, before Kratos/JWT auth handlers at 38+; rate-limiting runs later at 50). The handler fails closed (HTTP 500) when no validator is present. The composition root wires a `ConfigValidator` from `cfg.Auth.APIKey.Keys` when the mode is active. Architecture invariant test `TestAuthModes_AllModesHaveHandlerOrAreNone` pins that every non-None auth mode must contribute at least one Caddy handler.
- **test(#1303): four cross-cutting architecture invariants now enforced in `test/architecture/`.** Previously these patterns were enforced by code review only. Tests cover: (1) `TestDomainPackages_NoExternalImports` — no domain file may import adapters/app/cli/ports/plugins/middleware (single pre-approved exception: `internal/domain/site/site.go → internal/config` per ADR-068); (2) `TestConfigPackage_NoOuterLayerImports` — `internal/config` must not import outer layers; (3) `TestDockerErrorDetection_OnlyInClassifyDockerError` — all docker error string matching lives exclusively in `ClassifyDockerError`; (4) `TestLoadMergedConfig_RestrictedCallers` — `LoadMergedConfig` callers restricted to the approved allow-list (definition, bundle.go, env/resolver.go; `validate.go` included with a `TODO(#1301)` until that bypass is migrated). Pre-work: inline `isDockerNotFound` check in `image_inspect.go:145` migrated into `ClassifyDockerError` in `docker_errors.go`, consolidating all docker binary-absent detection into the canonical seam.

### Documentation

- **docs(#1270): vibewarden.reference.yaml — add 13 previously-missing top-level config sections.** Brings the reference file to full coverage of fields documented in llms-full.txt or defined in internal/config Go structs. Also fixes a class of latent default-bugs surfaced by the new TestReferenceYAML_UnmarshalsCleanly test: audit.enabled, audit.output, and resilience.circuit_breaker/retry fields now apply their documented defaults via setDefaults(), where previously they were silently zero.
- **docs(#1286): getting-started — document `vibew doctor --preflight` and `vibew bundle --print-deploy`.** Two pre-deploy verification commands were absent from the operator quick-start despite being part of the standard deploy loop. Added a "Pre-deploy validation" section between "Enable TLS for production" and "Validate your config" covering: `vibew doctor --preflight production` (five pre-deploy checks against the merged production config), `vibew bundle` (bundle step), and `vibew bundle --print-deploy --host <h> --user <u> --path <p>` (ad-hoc SSH override for CI / one-off deploys). Also corrects P2-severity drift in `docs/troubleshooting.md` and `llms-full.txt` (P2 is WARN, not FAIL — code is canonical).

### Security

- **fix(#1271): config — validate Deploy.Host (allowlist regex) + shell-quote in bundle output and stdout.** Closes shell-injection vector via crafted Deploy.Host values flowing into SSH command strings. Three-layer defense: config-load validation (rejects shell metacharacters), POSIX shell-quoting helper (`config.ShellQuoteSingleDeploy`, with `'\''` escape for embedded single-quotes) applied at all 5 SSH command emission sites, and `deploy.tmpl` uses single-quoted SSH target placeholders. Duplicate `shellQuoteSSHTarget` in `bundle_extras.go` replaced with the single canonical `config.ShellQuoteSingleDeploy`.
- **fix(#1267): authui — `return_to` parameter validates same-origin to close open-redirect vector.** Server-side `isSafeReturnTo` and client-side `safeReturnTo()` both reject external URLs, protocol-relative URLs, backslash variants, and CRLF-injected paths. Affected pages: `/auth/login`, `/auth/registration`.
- **fix(#1269): reject env names containing path-traversal sequences in `vibew probe --env` and `vibew doctor --preflight`.** New `validateEnvName` (`^[a-zA-Z0-9_-]+$`) returns `ErrInvalidEnvName`; defense-in-depth: resolved path is verified inside project root after `filepath.EvalSymlinks` to block symlink-escape via legitimately-named override files.
- **fix(#1301): consolidate env override path resolution through `env.FileResolver`.** `vibew bundle` (`prodConfigPathForEnv`) and `vibew validate` (`discoverProdOverride`) previously built the production override path inline, bypassing the resolver's allowlist and `filepath.EvalSymlinks` containment check added in #1269. Both callers now route through `resolveEnvOverridePath` backed by `env.FileResolver.ResolvePath` — single source of truth for env-name validation. A new `ResolvePath` method is added alongside the existing `Resolve`; it applies the same security checks but skips the lenient `LoadMergedConfig` step so callers can use their own strict loader (`config.LoadStrict` for validate, `LoadMergedConfig` for bundle).
- **fix(#1264): caddy auth handlers — strip ALL X-User-* headers from incoming requests + fix public-path prefix matching.** Closes identity-spoofing via forged X-User-* values in JWT mode (notably X-User-Name) and public-path bypass via prefix-sibling paths (e.g. /auth-evil matching /auth/*). Both Caddy-layer (config_handlers.go x-user-* glob) and Go-layer (stripXUserHeaders defense-in-depth) defenses now active.
- **fix(#1302): `auth.mode: api-key` is now actually enforced.** Previously this mode was a no-op — the validator existed but no Caddy handler invoked it, so services configured with `auth.mode: api-key` were silently unauthenticated. This release wires `APIKeyHandler` into the Caddy chain at priority 36, closing the gap. No config changes required. Operators upgrading must ensure clients have valid API keys before deploy; previously-passing unauthenticated requests will now be rejected with 401. Closes a latent OWASP A01:2021 (Broken Access Control) gap. ADR-103.

### Changed

- **chore(#1345): rename `OPENBAO_DEV_ROOT_TOKEN` → `OPENBAO_ROOT_TOKEN`.** Old name still recognized via deprecation warning in `vibew bundle` and a fallback in the credentials store for one minor release; will be removed in v0.20. The misleading `DEV_` prefix implied the token was only for dev use — it was always the credential used in prod contexts too. ADR-104.

- **chore(#1290): upgrade Ory Kratos image v1.3.1 → v26.2.0.** Catches up on 24+ CalVer versions of security/bugfixes. Five config/template files updated (docker-compose.yml, two templates, dev/kratos/kratos.yml, integration test image). The architect's pre-analysis suggested "no Go source changes" but four real breaking changes in the admin API required adapter fixes:
  - `PATCH /admin/identities/:id` (used by `DeactivateUser`) now requires JSON Patch (RFC 6902) shape `[{"op":"replace","path":"/state","value":"inactive"}]` with `Content-Type: application/json-patch+json` (was a bare `{"state":"inactive"}` JSON object).
  - `POST /admin/recovery/link` was removed; replaced with `POST /admin/recovery/code` (used by `generateRecoveryLink`).
  - `GET /admin/identities` pagination switched to 0-indexed pages; the adapter now translates caller-facing `Page=N` to wire-level `page=N-1`.
  - Session token detection: API-flow tokens (`ory_st_*` prefix) now use the `X-Session-Token` header on Kratos requests; browser cookies still use the `Cookie` header (auto-detected by prefix).
  Operators upgrading: pull the new image; `kratos-migrate` handles schema migrations automatically. Direct callers of vibewarden's admin adapter are unaffected — the breaking changes are absorbed inside the adapter.
- **chore(#1316): publish `llms-full.txt`, `llms.txt`, and `vibewarden.reference.yaml` as GitHub Release assets.** The website (vibewarden.dev) will fetch these at build time, eliminating the silent drift that bit v0.18.7. Mirrors the ADR-101 pattern already used for `agent-kickoff-{dev,deploy}.txt`. A new architecture invariant test (`test/architecture/release_assets_test.go`) fails the build if any of these files is absent or empty from the repo root.

### Removed

- **chore(#1302): delete orphan `internal/adapters/logprint/` package.** Zero callers in the main module. The package was superseded by `internal/adapters/log/` (slog-based) and was the only reason `fatih/color` would have remained exclusively as a logprint dependency. Removed `printer.go` and `printer_test.go`.
- **chore(#1300): remove dead StateSync port + adapters + domain/sync.** Zero external callers. Cross-instance state-sync was scoped under `epic:state-sync` but never wired into any handler chain. Files removed: `internal/ports/statesync.go`, `internal/adapters/statesync/` (5 files), `internal/domain/sync/` (2 files). `redis/go-redis` remains in go.mod (used by ratelimit adapter and plugin).

### Migration

**OpenBao token env var rename (#1345):**
- Operators with existing prod deployments using `OPENBAO_DEV_ROOT_TOKEN` in `.env`: `vibew bundle` now emits a deprecation warning + backward-compat fallback works for v0.19. Rename the variable in your `.env` before v0.20 ships.
- First-time prod deploys: just use `OPENBAO_ROOT_TOKEN` — `seed-secrets` writes it on first init.

**`auth.seed_demo_users` opt-in (#1335):**
- Projects with `auth.mode: kratos` that previously got auto-seeded demo identities (`demo@vibewarden.dev`, `alice@vibewarden.dev`) on first deploy must now set `auth.seed_demo_users: true` in `vibewarden.yaml` to retain that behavior.
- Greenfield Kratos projects: no action needed — demo seeding is correctly off by default.

## [v0.18.7] — 2026-05-05

Theme: doc-lie criticals from the 2026-05-03 cross-cutting audit (#1265, #1266, #1268). Three single-line fixes to surfaces that misled AI agents and operators. No code changes.

### Fixed

- **fix(#1265): `llms-full.txt` no longer claims `vibew init` generates the `/health` endpoint.** Stale line removed (was directly contradicting the post-#1202 Application contract). The example Python snippet stands on its own.
- **fix(#1266): CHANGELOG v0.18.3 image-identity error message now correctly cites v0.18.3 instead of v0.19.0.** The runtime error and `docs/troubleshooting.md` already had the right version; only the CHANGELOG block was wrong.
- **fix(#1268): `llms-full.txt` `security_headers.content_security_policy` default is now documented as `""` (disabled).** The previous documented default suggested CSP was set out of the box; the actual code default in `internal/config/config.go` is empty. `vibewarden.reference.yaml` already documented this correctly.

### Changed

- **chore: ADR audit cleanup** — applied the 2026-05-03 ADR audit (full report at `~/notes/vibewarden/audit-adr-2026-05-03.md`). 13 ADRs demoted to `docs/internal/` or `docs/observability.md`, 11 replaced with tombstones (includes ADR-497 anomaly), 3 ADRs gain new Status banners (ADR-058, ADR-063, ADR-070). ADR numbers remain stable (no renumbering); existing PR / commit references continue to resolve to demoted stubs or tombstones. ADR-074 missing-reference clarification added to `decisions/README.md`. Active ADR count drops to 42 KEEP; 3 pre-existing historical banners (ADR-080, ADR-081, ADR-088) unchanged. (Audit report: `~/notes/vibewarden/audit-adr-2026-05-03.md`.) *(Correction, #1456: "42 KEEP" is wrong. The audit covered 69 ADRs, of which 13 were demoted and 11 tombstoned, leaving **45 KEEP**. The demote, tombstone and status-banner counts in this entry are accurate; `decisions/README.md` carries the corrected summary.)*

## [v0.18.6] — 2026-04-30

Theme: single-issue patch release for the v0.18.5 Codex retro finding. `vibew dev`, `vibew bundle`, `vibew logs` now wrap raw Docker socket errors with an actionable operator hint (macOS / Linux per-OS recovery commands, original error preserved). New `ErrDockerSocketPermission` + `ErrDockerDaemonNotRunning` sentinels wrap the existing `ErrDockerUnavailable` umbrella; existing `errors.Is` callers continue to match. Substring detection consolidated into a single `ClassifyDockerError` helper (replaces the previous duplicated detection in compose-logs-stream and image-inspect adapters). 21 new tests + 4 build-adapter sad-path integration tests. No new ADRs.

### Changed

- **changed:** `vibew dev`, `vibew bundle`, and `vibew logs` now wrap raw Docker socket errors with an actionable operator hint (#1255). Substring detection on `permission denied while trying to connect to the docker API` and `Cannot connect to the Docker daemon` triggers a clean formatted block: "Ensure Docker Desktop is running... On macOS: open Docker Desktop. On Linux: sudo usermod -aG docker $USER && newgrp docker." Underlying error preserved below the wrapped message. `vibew probe` does not shell docker and is unaffected. New `ErrDockerSocketPermission` and `ErrDockerDaemonNotRunning` sentinels both wrap the existing `ErrDockerUnavailable` umbrella; existing `errors.Is(err, ErrDockerUnavailable)` callers continue to match. All three wired commands exit with code 3 on Docker unavailable. (retro-0.18.5 Codex finding)

## [v0.18.5] — 2026-04-30

Theme: v0.18.4 retrospective fixes — first cross-vendor smoke (Codex agent) surfaced LLM-shape assumptions that prior Claude smokes had absorbed implicitly. Six retro-tagged pipelines (#1242–#1247) covering: per-env error messages on `vibew probe` (CRITICAL — was telling production users to run `vibew dev`); ACME-aware TLS retry on `vibew probe --env <name>` (30s budget); SSH placeholder bracketing + new `deploy.host` config + Codex prompt preambles ("vibew init does not scaffold", "VibeWarden does not deploy for you"); `vibew bundle --print-deploy --host --user --path` ad-hoc override; `vibew doctor --preflight <env>` pre-deploy validation; AGENTS-VIBEWARDEN.md must-know checklist at the top. CLAUDE.md gains a §Architecture principles bullet locking cross-LLM literal-vs-template clarity. No new ADRs; all changes refine the v0.18.3/v0.18.4 architecture rather than establish new patterns.

### Added

- **`vibew doctor --preflight <env>`** (#1246) — pre-deploy validation against a named env (e.g. `--preflight production` reads `vibewarden.production.yaml`). Five new checks: DNS resolves the merged `tls.domain`, `server.port` is 443 for production, `deploy.target_platform` is set, app image arch matches `deploy.target_platform`, `tls.email` is configured (Let's Encrypt warning only). Reuses the env-resolver from #1233 and the image-inspect path from #1219. Static config + Dockerfile checks still run; preflight section appends afterward.

- **`vibew probe --env <name>` retries TLS handshake errors during ACME issuance** (#1243). When the probe hits a recognised TLS handshake error (`tls: internal error`, `tls: handshake failure`, `bad certificate`, `tls: protocol version not supported`) AND `--env` is set, retry every 2s for up to 30s with progress messages on stderr. After 30s, exit 1 with an actionable message pointing at `docker compose logs vibewarden | grep -i acme`. Default mode (no `--env`) does not retry on TLS errors — localhost dev cert is from Caddy's local CA; immediate failure is a real config bug. Recovers from the v0.18.4 retro Codex finding where the first probe right after `docker compose up -d` failed during ACME issuance and the unactionable `tls: internal error` was the only signal.

- **`vibew bundle --print-deploy --host <h> --user <u> --path <p>`** (#1245) — ad-hoc, per-invocation override for the printed "Next: deploy" stdout block. All three sub-flags required when `--print-deploy` is set; flag wins over `deploy.host` from `vibewarden.production.yaml`. Bundle README is unaffected (config and placeholder paths only). Useful for one-off deploys and multi-host CI without mutating config. (retro-0.18.4 follow-up)

### Changed

- **changed:** SSH target placeholder in vibew-emitted deploy commands is now `<your-ssh-user>@<your-ssh-host>` (was: `user@<domain>`). Codex agent followed the old form literally and hit auth failure on the v0.18.4 demo deploy. New `deploy.host` field in `vibewarden.production.yaml` (mirrors `deploy.target_platform`) — when set, `vibew bundle` stdout and bundle README substitute the configured host verbatim. Kickoff release artifacts (post-#1232) keep the bracketed placeholder forever (released-once, can't know any user's config). Two new prose preambles in the kickoff prompt clarify (a) `vibew init` does not scaffold app code/Dockerfile, (b) VibeWarden does not deploy for you. CLAUDE.md gains a §Architecture principles bullet locking the cross-LLM literal-vs-template clarity rule. (#1244, retro-0.18.4 Codex finding)

### Documentation

- **docs(#1247): AGENTS-VIBEWARDEN.md gains a "Quick reference (must-know checklist)" section at the top.** 6 lines for the must-knows (bind 0.0.0.0, listen on upstream.port, GET /health, Dockerfile EXPOSE match, no app security, run doctor && dev && probe). Lets agents start before reading the longer reference. Mirrored across the canonical doc, the init template, and llms-full.txt. (#1247, retro-0.18.4 Codex follow-up #6)

### Fixed

- **fixed:** `vibew probe --env <name>` now emits a per-env error message on connection-refused. Default mode still says `Stack is not running. Start with: vibew dev`. With `--env <name>`: lists real causes (bundle not deployed, host down, DNS misconfig, sidecar exited) without suggesting `vibew dev`. New `ErrDNSFailure` sentinel surfaces DNS resolution failures separately with their own actionable message. Failure modes pinned by golden tests across all four variants. (#1242, retro-0.18.4 Codex finding)

## [v0.18.4] — 2026-04-30

Theme: v0.18.3 retrospective fixes. Four retro-tagged pipelines (#1217 #1232 #1233 #1234) covering the dotfile-safe deploy contract (tar pipe replaces buggy scp glob across four surfaces — three retros flagged this), the systemic agent-kickoff-artifact pattern that makes vibewarden.dev's `/start` page fetch from main repo's release tag (eliminating drift by construction), the new `vibew probe` verb that bypasses macOS LibreSSL via Go's stdlib HTTP, and a Dockerfile-contract docs bullet about frozen-install lockfiles. Two small companion patches (#1237 release-artifacts dist path, #1238 dry-run workflow follow-up tracked separately). One ADR landed: ADR-101 (kickoff release artifacts, content authority) plus ADR-102 (vibew probe + reusable env-resolver pattern). Companion website work tracked at vibewarden/vibewarden.dev#95 — fetches the new artifacts at build time once this release is tagged.

### Added

- **`vibew probe [--env <name>]`** (#1233, ADR-102) — Go-stdlib HTTPS probe of `_vibewarden/health`. Default probes `https://localhost:<server.port>` with `InsecureSkipVerify` (bypasses macOS LibreSSL friction by construction). `--env <name>` resolves `vibewarden.<name>.yaml`, reads merged `tls.domain`, probes the production endpoint with full cert verification. Boot-gap retry: up to 10s when `components.upstream:"unknown"`. Generalizable env-resolver in `internal/app/env/` is available for future verbs to adopt (`vibew status --env prod`, `vibew validate --env prod`, etc.); migration of existing verbs is out of scope here.

- **Release artifacts: `agent-kickoff-dev.txt` and `agent-kickoff-deploy.txt`** (#1232, ADR-101). Goreleaser now emits both flavors of the canonical agent kickoff prompt as release assets, with `{{prjname}}`, `{{description}}`, and `{{domain}}` two-brace placeholders for consumers to substitute. Stable URL: `https://github.com/vibewarden/vibewarden/releases/latest/download/agent-kickoff-dev.txt`. The website (vibewarden/vibewarden.dev) will fetch these at build time, replacing the hand-rolled JS template literal that drifted across three retros (vibewarden.dev#95). Forensic CI test asserts both artifacts contain the post-#1138 deploy contract (`docker load -i image.tar && docker compose up -d`), include the post-#1217 tar pipe transfer, and do NOT contain `bash deploy.sh` or the buggy `scp -r .vibewarden/bundle/*` glob form.

### Documentation

- **docs(#1234): AGENTS-VIBEWARDEN.md Dockerfile contract gains a "frozen-install lockfiles" bullet.** Catches the v0.18.3 retro friction where an agent's `npm ci` Dockerfile failed at build time because no `package-lock.json` was shipped. Language-agnostic by examples (npm/pnpm/yarn/bun/pip-sync/cargo --locked). Mirrored across the AGENTS template, the docs example, and llms-full.txt.

### Fixed

- **fixed:** bundle stdout, bundle README, `vibew prompt-template --deploy` output, and `llms-full.txt § Agent Kickoff Prompt` all switch from `scp -r .vibewarden/bundle/* user@host:/path/` (which silently drops dotfiles like `.env`, `.credentials`, `.env.template` because shells don't include dotfiles in `*` glob) to a POSIX tar pipe: `tar -czf - -C .vibewarden/bundle . | ssh user@host 'tar -xzf - -C /opt/<app>/'`. Three retros (v0.18.1, v0.18.2, v0.18.3) flagged this; the v0.18.3 deploy shipped a "successful" stack that was missing `.env` and required manual recovery. Tar pipe is dotfile-safe by construction, single ssh connection, POSIX baseline. Forensic alignment test extended to enforce the new transfer command across all four surfaces and forbid the buggy form. (#1217)

## [v0.18.3] — 2026-04-28

Theme: v0.18.2 retrospective fixes. Six retro-tagged pipelines (#1219–#1224) covering image-identity collision (the "most dangerous failure mode" of the retro), `--rebuild` recovery flag, local logs wrapper, doctor pre-stack noise reduction, bundle freshness false-positive (also fixed a security-relevant symlink-escape bug discovered during review), and macOS LibreSSL advisory. One breaking-for-existing-images change is user-visible: `vibew dev` blocks on stale images from a different project, recoverable via `vibew dev --rebuild`. See "Behavior changes" first.

### Behavior changes

**`vibew dev` now blocks on stale images from a different project (#1219, ADR-100).**
`vibew build` stamps two Docker labels on every produced image:
`org.vibewarden.project-root-hash` (sha256 of the realpath — used for equality) and
`org.vibewarden.project-root` (informational literal path — shown in error messages).
`vibew dev` inspects these labels before compose-up and exits 1 with an actionable
message when the label is missing or points at a different project root.

This closes the v0.18.2 retro's silent-image-collision bug where a `qr-code-blackhole-app:latest`
image from a prior unrelated project of the same directory name was silently reused,
causing the stack to serve foreign content while reporting "healthy".

**Breaking for existing local images.** Every image built by VibeWarden ≤ v0.18.2 is
unlabelled. The first `vibew dev` after upgrading will block with:

```
Error: app image <tag> is missing the vibew project-root label.
  This image was built before VibeWarden v0.18.3 OR by something other than vibew build.
  Current project: <path>

Rebuild with: vibew dev --rebuild
```

Recovery: rebuild via `vibew build` (or `vibew dev --rebuild` once #1220 lands).
Custom user-managed images set via `app.image:` in vibewarden.yaml are skipped
automatically with an informational stderr line.

**Release gate satisfied by #1220.** `vibew dev --rebuild` ships in the same release
as #1219 (both in v0.18.3). The recovery command in the error message above is live.

### Changed

- **`vibew doctor` no longer probes runtime checks before `vibew dev` is up** (#1222). Three checks were misleading pre-stack: "Generated files", "Container health", "TLS certificate". Generated files + TLS certificate are now gated on stack-state detection (run only when `docker compose ps` returns containers); Container health is deleted entirely (covered by `/_vibewarden/health` since #1197). New `vibew doctor --help` text reflects the narrower scope: static config + Dockerfile + toolchain pre-stack; TLS + generated-files post-stack. Same misleading-warn class as the upstream-reachable check deleted in #1198.

### Fixed

- **`vibew bundle` no longer fires STALE warnings on a fresh build** (#1223). Root cause: `WriteInputDigest` was mutating the user's `.gitignore` to add `.vibewarden/` exclusions, which bumped the file's mtime inside the watched input set, tripping the freshness check on the next bundle. Fix: drop `.gitignore` mutation; vibew now writes `<projectRoot>/.vibewarden/.gitignore` (`*\n`) for self-contained exclusion. Freshness comparison switches from mtime to per-file SHA-256 (digest schema v2). The freshness block now lists up to 5 changed paths labeled `added`/`removed`/`modified` so users know exactly which file tripped the warning. Existing v1 digest files are treated as missing on first read — first post-upgrade bundle is FRESH baseline, no false positive.

### Added

- **`vibew doctor` advisory note for macOS**: system curl (LibreSSL) may fail handshake on the local dev cert. Doctor now prints a darwin-only note pointing at Homebrew curl + python3 ssl alternatives. See `docs/troubleshooting.md` for the workarounds. (#1224)
- **`vibew dev --rebuild`** — collapses the four-command rebuild dance
  (`vibew down && docker rmi <tag> && vibew build && vibew dev`) into a single command
  (#1220). Stops the stack, removes the resolved app image, rebuilds via `vibew build`
  (which stamps #1219's identity labels on the new image), then starts the stack.
  Volumes are preserved by default; pass `--rebuild --volumes` for explicit named-volume
  reset (Postgres data, Let's Encrypt certs, etc.). This is the recovery path for
  the image-identity mismatch block introduced by #1219 in this same release.
- **`vibew logs [--tail N] [--follow] [--since <duration>] [<service>...]`** — local dev-stack logs wrapper (#1221). All services interleaved by default; positional service args (variadic, e.g. `vibew logs vibewarden app`) scope the output. `--tail` defaults to 100. `--follow` streams. `--since` accepts any duration docker compose supports. Stack-not-running emits `Stack is not running. Start with: vibew dev` (exit 1). Unknown service lists known service names. Docker unavailable maps to exit 3 via the existing `ports.ErrDockerUnavailable` sentinel.

## [v0.18.2] — 2026-04-28

Theme: v0.18.1 retrospective fixes. Eight retro-tagged issues + two smoke catches covering health-endpoint correctness, deploy-pipeline drift, language-agnostic onboarding, and a CI guard against re-introducing removed artifacts. Two breaking changes are user-visible: the `/_vibewarden/health` JSON wire format and `vibew bundle`'s arch-mismatch behavior. See "Breaking changes" first.

### Breaking changes

**`/_vibewarden/health` wire-format change** (#1197, ADR-098). If you parse the JSON
body of this endpoint, update your parser before upgrading.

| Field | Before | After |
|---|---|---|
| `components.upstream` | `"healthy"` / `"unhealthy"` / `"unknown"` | `"ok"` / `"failing"` / `"unknown"` |
| outer `status` | always `"ok"` (hardcoded) | `"ok"` / `"degraded"` / `"failing"` (worst-component-wins) |
| HTTP status | 200 | 200 (unchanged) |

`"unknown"` on `components.upstream` now means only one thing: the first probe has not
yet completed (boot gap of ~5–10s). After that it is always `"ok"` or `"failing"`.

**`vibew bundle` arch mismatch is now a hard failure** (#1200). Previously the mismatch
emitted a warning and the bundle was written anyway. Any CI or deploy script that
continued past a `vibew bundle` warning is now broken: the command exits with code 1
and writes no files. Fix: run `vibew build --platform linux/amd64` before `vibew bundle`
when the image arch does not match the VPS target.

### Added

- **Bundles include an auto-generated `MANIFEST.md`** listing every file in the bundle with a one-line description (#1204). Entries are sorted alphabetically; unknown files receive a generic "bundle artifact" description so future generators don't silently drop entries.
- **Read-only inspection recipes** (logs, ps, healthcheck) are now documented in the bundle README (#1204). Folds in the dropped `vibew remote logs` proposal.
- **`vibew prompt-template`** — emits the canonical agent kickoff prompt to stdout (#1203, ADR-099). Two flavors: default (dev only) and `--deploy` (adds bundle + scp + ssh + healthcheck). Always uses `vibew init --name <prjname> --describe "<desc>"`. `--domain` is required when `--deploy` is set. See `docs/agent-kickoff.md` and ADR-099.

### Changed

- **`vibew doctor` no longer probes the upstream port directly** (#1198). The check was structurally wrong — the upstream lives on the docker-compose internal network, never bound to the host — and produced misleading "unreachable" warnings before `vibew dev` ran. Runtime upstream health is reported by `/_vibewarden/health` (#1197).
- **Bundle README now opens with a fenced shell block containing the literal deploy commands** (was: prose-only) (#1204). `app.name` and `tls.domain` are substituted; empty values produce `<your-app>` / `<your-domain>` placeholders. With `--skip-image` the `docker load -i image.tar &&` clause is omitted so the block is always copy-pasteable.
- **`vibew bundle` stdout now prints the literal `ssh`/`scp`/`docker compose up -d` sequence** with `app.name` and `tls.domain` substituted (#1204). An agent has a copy-pasteable next step without opening the README.

### Fixed

- **chore(#1201): removed-artifact CI grep guard added** (`internal/quality/removed_artifacts_test.go` + `.github/removed-artifacts.txt`). First entry: `deploy.sh`. Fails CI if a removed-artifact name appears outside `CHANGELOG.md` / `decisions/`. Add new entries to the registry when deprecating a named artifact. Also fixes 4 stale `deploy.sh` godoc references in `internal/app/bundle/` and 3 stale test-assertion references in `internal/app/bundle/` and `test/integration/`.
- **docs(#1202): removed false claims that `vibew init` scaffolds app code or a starter `main.go`.** The sidecar is language-agnostic and only writes config + AGENTS files. Added an `## Application contract` section to `docs/examples/AGENTS-VIBEWARDEN.md` with language-neutral requirements (listen on `upstream.port`, bind to `0.0.0.0`, serve `GET /health`). `vibew init` now prints a 3-line next-steps hint pointing at the contract and at `vibew prompt-template`.
- **fix(#1213): init AGENTS template now contains the language-agnostic `## Application contract` section.** #1202 updated `docs/examples/AGENTS-VIBEWARDEN.md` (the canonical reference) but missed the actual init template at `internal/cli/templates/agents/agents-vibewarden.md.tmpl`, so generated agent docs still carried the old `## Required: /health endpoint` heading. Added a smoke regression test asserting the generated file contains the new section.
- **fix(#1215): `vibew bundle` now substitutes `tls.domain` from `vibewarden.production.yaml`** into the README's fenced deploy block and the "Next: deploy" stdout block. Previously the substitution only consulted the un-merged base config; production-only domains rendered as `<your-domain>` placeholder, defeating the purpose of #1204's copy-pasteable deploy commands. Added a regression test covering domain pickup from production.yaml.
- **`vibew bundle` now fails (was: warned) when image architecture doesn't match `deploy.target_platform`** (#1200). The primary case is Apple Silicon builds (linux/arm64) landing on amd64 VPS hosts without being noticed. On mismatch the bundle aborts before writing any files and prints: `image arch is linux/arm64, target is linux/amd64. Rebuild with: vibew build --platform linux/amd64` / `Then re-run: vibew bundle`. Default target is `linux/amd64`. Override via `--target-platform` flag or `deploy.target_platform` in `vibewarden.production.yaml`.
- **`/_vibewarden/health` now reports real upstream state** (#1197). Previously the route was a hard-coded Caddy `static_response` that always returned `"upstream":"unknown"` regardless of actual upstream health. The existing `HTTPChecker` adapter, `UpstreamHealthChecker` port, and `UpstreamHealth` domain entity were fully implemented but never wired into the production composition root. Fix: the route is replaced by a new `vibewarden_health` Caddy handler module that reads the cached probe result from `RuntimeServices`; the probe default changes from `enabled: false` to `enabled: true` with interval=5s/timeout=2s; the checker is constructed, started, and stopped in `cmd/vibewarden/wiring_serve.go`.
- **`docker compose` project name is now consistent between `vibew dev` and the bundled deploy** (#1199). Both environments use the canonical `app.name` from `vibewarden.yaml`. Previously `vibew init` only wrote `name:` when `--name` was passed; without it, `vibew dev` derived the project name from the directory basename and `vibew bundle` fell through to a legacy image-tag branch that yielded `vibewarden-app`, leaving `docker ps | grep <app>` returning different containers in each environment. Fix: `vibew init` and `vibew wrap` now unconditionally write `name:`, defaulting to the directory basename. `ComposeProjectName()` no longer has an `App.Image` derivation branch. `DeriveProjectName()` is now a thin sanitising wrapper around `ComposeProjectName()`.
- **Upgrade note (#1199):** existing remote deployments running under the old project name `vibewarden-app` should run `docker compose -p vibewarden-app down` ONCE on the remote before bringing up the new stack. The bundle README includes this note.

---

## [v0.18.1] — 2026-04-28

Theme: polish from the v0.18.0 deploy to demo.vibewarden.dev and follow-up smoke testing. No new features; UX and correctness tightening.

### Changed

- **`vibew validate` auto-checks `vibewarden.production.yaml` when present** (#1180). Previously only the base file (or the file passed via `--config`) was checked, so production-only failures (WAF `mode: log`, ACME-incompatible domain in prod overrides, etc.) silently passed unless the user knew to invoke validate twice. Now `vibew validate` (no args) discovers `vibewarden.production.yaml` next to `vibewarden.yaml` and runs all 5 runtime checks against both files. FAIL rows annotate the source: `FAIL (vibewarden.production.yaml)  waf.mode: log — ...`. Explicit `--config <file>` keeps the existing single-file behavior.
- **`vibew add tls --domain X` auto-sets `provider: letsencrypt` for LE-compatible domains** (#1188). Previously only wrote the domain to `vibewarden.production.yaml`, leaving the merged config with `provider: self-signed` (from base) plus a real-world domain — the v0.18.0 deploy to `demo.vibewarden.dev` had to manually edit production.yaml. Now the command classifies the domain via the same checker `vibew validate` uses (`internal/app/tlsdomain`); LE-compatible domains get `provider: letsencrypt` + domain; localhost / IP / RFC 1918 / `.local` / `.test` domains get only the domain plus a stderr hint about picking a provider manually. Explicit `--provider <self-signed|letsencrypt|external>` flag honored as override.

### Fixed

- **`vibew status` annotates self-signed dev cert** (#1181). Self-signed dev certs (~12-hour TTL, auto-rotated by Caddy) used to render as `TLS: obtained (expires in 0 days)   OK` — technically correct (rotation happens) but visually alarming. The classifier now returns `KindSelfSignedLocal` whenever the cert was issued by the local CA regardless of `tls.provider` config, so the existing dev annotation from #1143 / ADR-095 fires correctly.
- **Match Caddy intermediate-CA issuer CN via prefix, not equality** (#1194). The #1181 fix used exact-equality on `"Caddy Local Authority"` but Caddy stamps the leaf's issuer as the intermediate CA's CN — e.g. `"Caddy Local Authority - ECC Intermediate"` or `"... - RSA Intermediate"`. The equality check never fired, so dev certs were still classified as `KindObtained` with `expires in 0 days`. Fix: `tlsdomain.IsCaddyLocalIssuer(cn)` uses `strings.HasPrefix` on the constant prefix `"Caddy Local Authority"`. All three classifier sites (in-process resolver, handshake resolver, app-layer fallback) use the helper. Surfaced by v0.18.0 smoke test pass-2.
- **`vibew obs up` success message lists all UIs** (#1186). Previously printed only Grafana + Prometheus URLs; now also lists Loki (`/ready`) and Jaeger. Ports come from `observability.*_port` config keys (Jaeger is hardcoded — Jaeger port is not yet a config key).

---

## [v0.18.0] — 2026-04-28

Theme: agent-deploy stability. Every entry below traces to the qr-dali deploy retrospective on v0.17.0 (~/notes/vibewarden/retro-0.17.0.md). Three blockers found in v0.18.0-candidate smoke testing were fixed before tagging (#1176, #1177, #1178, #1184).

### Migrating from v0.17.0

This release trims CLI surface and tightens validation. Most users upgrading from v0.17.0 will be unaffected; the following breaking-ish changes have direct migration paths:

| If you used (v0.17.0) | Use instead (v0.18.0) |
|-----------------------|------------------------|
| `vibew dev --observability` | `vibew dev` then `vibew obs up` (and `vibew obs down` to tear it down) |
| `vibew restart` | `vibew build && vibew dev` (rebuild + restart) or `vibew down && vibew dev` (clean restart) |
| `cd .vibewarden/bundle && ./deploy.sh user@host` | `ssh '<your-ssh-user>@<your-ssh-host>' mkdir -p /opt/<your-app>` → `tar -czf - -C .vibewarden/bundle . \| ssh '<your-ssh-user>@<your-ssh-host>' 'tar -xzf - -C /opt/<your-app>/'` → `ssh '<your-ssh-user>@<your-ssh-host>' 'cd /opt/<your-app> && docker load -i image.tar && docker compose up -d'` → verify with `curl https://<your-domain>/_vibewarden/health` (port **443** in production, not 8443). The bundle's `README.md` documents this contract. *(Transfer step updated in v0.18.4, #1217. v0.18.0 originally documented `scp -r .vibewarden/bundle/*`, which silently drops dotfiles such as `.env`; use the tar pipe.)* |
| `vibew init` produced a `Dockerfile` placeholder | Write your own Dockerfile against the contract in `AGENTS-VIBEWARDEN.md` §Dockerfile contract (alpine base, `EXPOSE` matches `upstream.port`, no `HEALTHCHECK`, multi-stage for compiled languages, builder image major.minor matches your toolchain manifest). `vibew doctor` validates the Dockerfile against this contract. |
| Multi-site projects (`sites/<name>/vibewarden.yaml`) ran end-to-end | Multi-site is post-v1. `vibew validate` and `vibew add` now refuse multi-site configs; the production-deploy architecture is tracked in #1169. Multi-site `vibew dev` (local reverse-proxy of N apps) keeps working. |
| `.env` with `VIBEWARDEN_APP_IMAGE=vibewarden-app:latest` (legacy tag) | `vibew validate` now FAILs on the legacy tag. Run `vibew bundle --overwrite` to regenerate `.env` with the project-scoped tag, or edit by hand. |

If `vibew validate` or `vibew doctor` start FAILing on a previously-clean project, the most likely causes are above. Each FAIL row carries an actionable hint pointing at the fix.

### Added

- **`vibew doctor` Dockerfile lint** (#1140). Doctor now validates user-written Dockerfiles against the contract documented in AGENTS-VIBEWARDEN: alpine base, `EXPOSE` matches `upstream.port`, no `HEALTHCHECK` directive, non-root `USER` (warn), multi-stage build for compiled languages, and builder image major.minor matches the project's toolchain manifest (`go.mod`, `.nvmrc`, `pyproject.toml`). The toolchain-match check pre-empts the qr-dali deploy retro's #1 opaque error: `go mod download exit 1` masquerading as a build failure when really it's a Go-version mismatch between the Dockerfile and the project. Closes the loop on #1139's "stop generating placeholder Dockerfile" decision.

- **`vibew obs up` / `vibew obs down`** (#1149) — bring up / tear down the Prometheus + Grafana observability profile against the running dev stack. Uses Docker Compose profiles; the obs services share the same compose project as the main stack but are gated by the `observability` profile. Run `vibew dev` first, then `vibew obs up`.

- **`vibew bundle` now prints a "Sensitive files in this bundle" awareness block** (#1142, [ADR-094](decisions/adr-094-bundle-sensitive-files-awareness-block.md)). After writing the bundle, `vibew bundle` scans the output directory and prints a stable awareness block listing any credential or key files (`.env`, `.credentials`, `kratos/secrets`, `*.pem`, `*.key`, `*.token`) when they are present. The block appears after the `Contents:` listing and before the `Next:` hint. The block is omitted entirely when no sensitive files are detected — no flag, no env var, no opt-out. The bundle `README.md` gains a `## Secrets` section documenting the credential surface.

### Fixed

- **Observability config files now generated as files, not empty directories** (#1184). PR #1182 removed the `cfg.Observability.Enabled` gate from the compose template (correct — `profiles: [observability]` is the new gate) but left the same gate on the file generator at `internal/app/generate/service.go:292`. Result: when `vibew obs up` ran the obs profile, Docker auto-created missing bind-mount sources as empty directories, and Prometheus / Loki / Grafana / Promtail / otel-collector all failed to start with `not a directory: Are you trying to mount a directory onto a file (or vice-versa)?`. Fix: remove the gate symmetrically — the file generator now always writes obs configs, regardless of `Observability.Enabled`. The configs are inert until the obs profile activates.

- **`vibew bundle --skip-image` now works on a fresh `vibew init` project** (#1178). The generated `vibewarden.production.yaml` carried a stale `tls: provider: letsencrypt` block that #1145 was supposed to remove. With no `tls.domain` set, validation failed at bundle time with an opaque `tls.domain is required when tls.provider is "letsencrypt"`. Fix: production template strips the `tls:` block (it was only relevant after `vibew add tls --domain ...`); template test asserts the absence as a regression guard; bundle's error wrapper now hints at `vibewarden.production.yaml` so any user who DOES set `tls.provider` without a domain knows where to look.

- **`vibew obs up` / `vibew obs down` actually work** (#1176, #1177, [ADR-097](decisions/adr-097-obs-up-down-fix.md)). Two release-blocker bugs in v0.17.0's #1149: (a) `vibew obs up` silently no-opped because the generated compose only included the obs services when `cfg.Observability.Enabled = true` — the profile gate was never hit; (b) `vibew obs down` stopped the entire project because compose's `--profile X` flag doesn't scope `down`. Fix: obs services emit unconditionally in the compose, gated by `profiles: [observability]`. `obs down` now runs service-targeted `compose stop + rm` against `grafana`, `prometheus`, `loki`, `promtail`, `otel-collector`, and `jaeger` only — main stack is preserved.

- **`vibew status`: disabled features now show OFF instead of probing and failing; self-signed dev TLS no longer triggers near-expiry alarm** (#1143, [ADR-095](decisions/adr-095-status-three-state-ok-off-fail.md)). The status dashboard now uses three text labels — `OK`, `OFF`, `FAIL` — instead of `✓`/`✗` glyphs. Features disabled in config (auth off, metrics off) render `OFF` and suppress the HTTP probe entirely; false alarms such as `✗ Auth (Kratos) unreachable` on a `vibew dev` stack with `auth.mode: none` are eliminated. Self-signed dev TLS (`KindSelfSignedLocal`) maps to `OK` with a `self-signed (dev)` annotation; expiring-soon certs (`KindExpiringSoon`) also map to `OK` with an annotation — `FAIL` is reserved for `KindFailing` (ACME renewal failure). A one-line legend (`States: OK = healthy   OFF = disabled   FAIL = check failed`) is printed below the table header. TTY output is coloured (green/dim/red); non-TTY and `--no-color` output is plain text.

- **`vibew bundle` staleness check now uses content-hash, not mtime** (#1146, [ADR-089](decisions/adr-089-bundle-image-health-tag-scoping-freshness-arch.md) §Refinement). `touch vibewarden.yaml` (no content change) no longer triggers a false STALE warning. SHA-256 is computed over the same file set the existing staleness walker considers (same `.gitignore` / `.dockerignore` / `hardIgnoreDirs` rules). The digest is stored at `.vibewarden/.input-digest` after every successful bundle and auto-appended to the project `.gitignore`. First-run and corrupt-digest paths fall back to the existing mtime comparison — no flag-day on upgrade.

- **`vibew bundle` no longer ignores the cwd-basename fallback for project name** (#1141, [ADR-093](decisions/adr-093-bundle-image-name-cwd-basename-fallback.md)). With no `name:` field set, `vibew bundle` and `vibew bundle --build` now both look for `<dirname>-app:latest`, matching the documented behavior. Previously `vibew bundle` resolved the image tag via `cfg.ComposeProjectName()` which silently fell through to the literal `"vibewarden"` when `ProjectRoot` was not populated by the loader, while `vibew bundle --build` correctly derived the cwd-basename — two different names from the same input. `deriveProjectName` is now the single project-name authority inside `runBundle`; its result is fed to both the image-tag default and the `--build` step.

- **`vibew validate` ACME-incompatible-domain message uses singular `tls.domain`** (#1179). The error message was pointing users at `tls.domains` (plural list) — a non-existent key. The config field is `tls.domain` (singular string). Surfaced during v0.18.0-candidate smoke testing.

### Changed

- **`vibew validate` now checks name collision, EXPOSE/upstream.port mismatch, image-tag drift, ACME-incompatible domain, and WAF prod-mode sanity** (#1144). Five runtime checks run after strict schema validation and catch conditions that cause the next `vibew bundle` or `vibew up` to fail. Each failing check emits a `FAIL` row on stderr with an actionable hint; checks that do not apply (no Dockerfile, no `.env`, non-ACME provider) are silently skipped. Exit code 1 when any check fails. New config key `waf.acknowledge_log_mode: true` suppresses the WAF log-mode check when intentional.

- **Multi-site projects flag-gated as post-v1** (#1150). `vibew validate` and `vibew add` now refuse multi-site configs with a clear "see #1169" message. `vibew bundle`'s existing hard-fail updated to point at the same tracking issue. Multi-site dev (`vibew dev` reverse-proxying multiple apps on host headers) keeps working — only the production-deploy path is gated. The architecture for multi-app-per-VM bundles is tracked in #1169 (post-stable).

- **`vibew eject` clarified as the non-Docker escape hatch** (#1147, [ADR-096](decisions/adr-096-vibew-eject-keep-and-clarify-non-docker-escape-hatch.md)). The `--help` lead line and the agents-template description now make clear: `vibew bundle` is the canonical Docker Compose path; `vibew eject` produces raw Caddy JSON for vanilla-Caddy / non-Docker deploys. No behavior change. The deeper consolidation (`vibew bundle --target ...`) is tracked separately.

- **`vibew init` now generates a minimal `vibewarden.production.yaml`** (#1145). The generated file no longer carries commented `# auth: ...`, `# admin: ...`, `# rate_limit: ...` stubs. Override patterns moved to `docs/examples/production-overrides.md`. Per CLAUDE.md §Artifact policy: examples belong in docs, not in live config. `vibew add tls` / `vibew add waf` continue to work; they don't depend on the stubs being present.

- **`vibew init` no longer generates a placeholder `Dockerfile` or `.dockerignore`** (#1139). `AGENTS-VIBEWARDEN.md` now carries a Dockerfile contract checklist; agents and users write their own Dockerfile against that contract. Migration: existing projects that already have a Dockerfile are unaffected. New projects must write a Dockerfile after `vibew init` — see `AGENTS-VIBEWARDEN.md` §Dockerfile contract.

### Removed

- **`vibew dev --observability` flag** (#1149). Replaced by the new `vibew obs up` / `vibew obs down` subcommand pair. Migration: `vibew dev && vibew obs up` (run `vibew obs up` after the main stack is running). Per CLAUDE.md §Architecture principles: trim CLI surface; `vibew dev` is the core loop, observability is opt-in tooling.

- **`vibew restart` removed** (#1148). For incremental rebuilds use `vibew build && vibew dev` (`vibew dev` auto-recreates stale app containers). For a clean restart of a wedged stack use `vibew down && vibew dev`.

- **`deploy.sh` no longer ships in the bundle** (#1138). The qr-dali deploy retrospective surfaced that the bundled script's hardcoded healthcheck port (8443, the dev port) reported false failures on successful production deploys (which listen on 443 with TLS). The bundle's `README.md` now describes the deploy contract directly — what the bundle is, where it goes, and the two non-obvious traps (the remote directory must exist before copying; healthcheck port in production is 443, not 8443). Operators and AI agents own the `scp` / `ssh` / `docker compose up -d` chain themselves. ADR-088 marked as superseded. See `CLAUDE.md` §Architecture principles → Artifact policy for the rationale (no example-shaped middle-ground artifacts).

  **Migration:** if you scripted around `cd .vibewarden/bundle && ./deploy.sh user@host`, replace it with the steps the bundle README now describes: `ssh '<your-ssh-user>@<your-ssh-host>' mkdir -p /opt/<your-app>` → `tar -czf - -C .vibewarden/bundle . | ssh '<your-ssh-user>@<your-ssh-host>' 'tar -xzf - -C /opt/<your-app>/'` → `ssh '<your-ssh-user>@<your-ssh-host>' 'cd /opt/<your-app> && docker load -i image.tar && docker compose up -d'` → `curl https://<your-domain>/_vibewarden/health`. *(Transfer step updated in v0.18.4, #1217. The `scp -r .vibewarden/bundle/*` form documented here at v0.18.0 silently drops dotfiles such as `.env`.)*

---

## [v0.17.0] — 2026-04-25

**Theme: architectural cleanup + LE preflight + bundle correctness.**

Three areas of work converged in this release:

1. **Bundle correctness** (#1084–#1091, ADR-088, ADR-089) — project-scoped image tags, image health block, staleness/arch warnings, local deploy.sh convention, TLS state in status/doctor, hand-written comment preservation in `vibew add`.
2. **LE rate-limit preflight** (#1057, [ADR-090](decisions/adr-090-le-rate-limit-preflight.md)) — `vibew doctor` now queries crt.sh before any ACME attempt, preventing blind exhaustion of the 5-certs/domain/week limit.
3. **Architectural cleanup pass** — ports-purity invariant now enforced in CI (#1099, ADR-067), `internal/config` god package split into 11 per-concern files (#1100), Caddy handler DI fixed a real pre-v0.16.0 bug (#1102, ADR-092), middleware log drops are now observable via Prometheus (#1104), oversized functions extracted (#1105), dead `SessionCheckerToIdentityProvider` adapter purged (#1106), and three outbound port interfaces relocated from `internal/app/` to `internal/ports/` (#1107, ADR-091).

**No new breaking changes** beyond the project-scoped image tag (see Breaking section).

### Breaking

- **`VIBEWARDEN_APP_IMAGE` default tag is now project-scoped** (#1084, [ADR-089](decisions/adr-089-bundle-image-health-tag-scoping-freshness-arch.md)). `vibew init`, `vibew wrap`, and `vibew bundle` no longer write the generic `vibewarden-app:latest` tag that collided across all projects on the same workstation. The generated `.env` and `docker-compose.yml` now use `<project>-app:latest` (e.g. `mysite-app:latest`). Existing v0.16.0 projects carrying the old tag will see a migration warning on every `vibew validate` run until you update `.env` — run `vibew bundle --overwrite` or follow the `sed` one-liner in the warning.

### Added

- **LE rate-limit preflight in `vibew doctor`** (#1057, [ADR-090](decisions/adr-090-le-rate-limit-preflight.md)) — when `tls.provider: letsencrypt` is configured, `vibew doctor` queries the public [crt.sh](https://crt.sh) Certificate Transparency log to count certificates issued for the registered domain in the last 168 hours. Reports WARN at 4/5, FAIL at 5/5. Degrades to WARN when crt.sh is unreachable. Opt-out: `--skip-le-preflight` flag or `tls.skip_rate_limit_check: true`.
- **`vibew doctor --skip-le-preflight`** (#1057) — suppresses the LE rate-limit CT log check for a single invocation.
- **`tls.skip_rate_limit_check`** config key (#1057) — persistent opt-out for the LE rate-limit preflight. Defaults to `false`.
- **`vibew bundle --build`** (#1084) — runs `vibew build --platform <target>` before inspecting or packaging; use when the image is missing or stale.
- **`vibew bundle --allow-stale`** (#1085) — suppresses the STALE freshness warning; bundle proceeds regardless of source-file mtime.
- **`vibew bundle --target-platform linux/<arch>`** (#1091) — overrides the default expected deployment platform (`linux/amd64`); use for Graviton / Pi / arm64 servers.
- `vibew validate` now emits a migration warning to stderr when `.env` contains the legacy `vibewarden-app:latest` tag. (#1084)
- **`vibew down`** (#1089) — stop the local dev stack. Runs `docker compose down` in the project's `.vibewarden/` directory, preserving data volumes by default. Pass `-v`/`--volumes` to also drop named volumes (destroys Kratos DB state).
- **`vibew dev --verbose`** (#1075) — streams docker compose output during startup so the user can see image pulls and container boot messages in real time instead of a silent wait.
- **`vibewarden_event_log_drops_total` Prometheus counter** (#1104) — new metric with labels `{middleware, reason}` incremented whenever a structured log or audit event is dropped instead of delivered. Previously silent; now visible in Grafana without any dashboard changes.
- **`CircuitBreakerFactory` port** (#1102, [ADR-092](decisions/adr-092-caddy-handler-dependency-injection.md)) — new outbound port interface in `internal/ports/` allowing Caddy handlers to receive a circuit-breaker factory via the `RuntimeServices` registry rather than constructing one directly.
- **`vibew init` positional arg produces actionable error** (#1076, #1117) — running `vibew init myapp` now explains the cwd convention and exits non-zero instead of silently ignoring the argument.
- **`vibew dev` prints startup summary** (#1093) — dev URL, logs hint (`docker compose -f .vibewarden/compose.yaml logs -f`), and stop hint (`vibew down`) printed after successful startup.
- **`.vibewarden-version` file removed** (#732, #1116) — obsolete since the wrapper-less era; `vibew` no longer creates or reads it.

### Changed

- **`vibew bundle` now prints an image health block before writing any files** (#1084, #1085, #1091). Tag, digest, arch, creation timestamp, size, target platform, freshness verdict, and warnings are printed to stdout once per invocation in a stable key-value layout parseable without ANSI colour.
- `vibew bundle` aborts with exit code **2** (image missing) or exit code **3** (docker daemon unreachable) rather than a generic exit 1. Exit code 0 includes successful bundles with stale/arch warnings.
- **Bundle `deploy.sh` now runs locally** (#1087, [ADR-088](decisions/adr-088-deploy-sh-local-run-convention.md)). One command on the workstation — `cd .vibewarden/bundle && ./deploy.sh user@host` — scps the bundle, loads the image, runs `docker compose up -d`, and probes `/_vibewarden/health` on the remote. The script accepts `user@host[:/remote/path]` and defaults the remote path to `~/vibewarden-bundle`.
- **`vibew status` and `vibew doctor` now report TLS state** (#1090, #1078). The status table and doctor checks surface the live Caddy TLS state: `Obtaining` (ACME in progress), `Obtained` (cert active), `Failing` (ACME failed), or `SelfSignedLocal` (dev self-signed cert). Previously only a binary up/down was shown.
- `vibew add` commands that hit an unparseable YAML file now fail fast with a `vibew validate` remediation hint instead of silently rewriting. (#1086)
- **`internal/config/config.go` split into 11 per-concern files** (#1100, #1131) — no behaviour change, public API unchanged. Files: `config.go` (types), `load.go`, `merge.go`, `validate.go`, `defaults.go`, `tls.go`, `auth.go`, `plugins.go`, `sites.go`, `secrets.go`, `override.go`. Reduces edit-conflict surface for parallel agent work.
- **Caddy handlers now receive dependencies via `RuntimeServices` registry** (#1102, [ADR-092](decisions/adr-092-caddy-handler-dependency-injection.md)) — wired from `cmd/vibewarden/`. Eliminates the ad-hoc per-handler constructor pattern and keeps `internal/app/` free of adapter imports.
- **Middleware helpers replace `_ = logger.Log(...)` silent discards** (#1104, #1129) — `logEvent` and `logAudit` helpers call `slog.Warn` on drop and increment `vibewarden_event_log_drops_total`.
- **`BuildCaddyConfig`, `Proxy.forward`, `Proxy.handleRequest` refactored** (#1105, #1132) — extracted helpers reduce the three functions from 329/309/183 LOC to 19/27/15 LOC. No behaviour change; covered by existing tests.
- **Three outbound port interfaces relocated from `internal/app/*` to `internal/ports/`** (#1107, #1126, [ADR-091](decisions/adr-091-ports-hygiene.md)) — `AuditLogger`, `EventLogger`, and `MetricRecorder` are now package-level ports, not embedded in app packages. Callers import from `internal/ports/`.
- **`AdminServerIface` renamed to `AdminServerAPI`** (#1107, #1126) — aligns with the `*API` naming convention for inbound port interfaces. Update any external test helpers that referenced the old name.
- **`llms-full.txt` and examples use `vibewarden.production.yaml`** (#1108, #1114, #1120) — non-existent `--config` flag removed; `vibewarden.prod.yaml` references corrected to `vibewarden.production.yaml` throughout.
- **`/_vibewarden/healthz` corrected to `/_vibewarden/health`** (#1109, #1121) — docs, example configs, and reference YAML all now point to the real endpoint.
- **`vibew init` vs `vibew wrap` comparison table added to README and getting-started** (#1110, #1122) — clarifies that the two commands produce different scaffolding; old docs incorrectly implied they were equivalent.
- **`vibew dev --watch` and `vibew dev --observability` documented in CLI reference table** (#1112, #1113, #1125) — previously missing from `llms-full.txt`.
- `github.com/moby/patternmatcher` promoted from indirect to direct dependency — already vendored via Docker client, Apache 2.0.

### Fixed

- **CRITICAL: Caddy handlers were silently routing audit and log events to `/dev/null` since before v0.16.0** (#1102, #1130). Eight handlers constructed their audit/log sinks via `io.Discard` because the wiring in `cmd/` never reached the handler constructors. The `RuntimeServices` registry fix (#1102) closes the circuit: all handlers now receive the sinks configured in `vibewarden.yaml`. If your Grafana dashboard showed zero `audit.*` events despite traffic, this is why.
- **`vibew dev` surfaces docker compose stderr on failure** (#1075, #1093). Previous releases swallowed compose errors and returned a bare exit code; failures now include the full compose stderr in the error message.
- **`vibew dev` no longer silently exits 0** (#1088). After a successful startup the command now prints the dev URL and stop/logs hints.
- `vibew add tls` no longer silently regenerates `vibewarden.production.yaml`, wiping commented-out stanzas (WAF block mode, auth, headers). Comments/ordering/whitespace preserved via AST edit. (#1086, #1094)
- **`vibew doctor` no longer reports "expires 0 days" for self-signed certs** (#1078, #1096). Self-signed local certificates are now identified and reported as `SelfSignedLocal` instead of triggering a spurious near-expiry warning.
- **`vibew add` preserves hand-written comments in `vibewarden.production.yaml`** (#1086, #1094) — AST-level upsert replaces the previous marshal/unmarshal round-trip that dropped all comments.
- **Ports-purity invariant now enforced in CI** (#1098, #1099, #1119) — the architectural test that prevents `internal/app/*` from importing adapter packages was previously gated behind a build tag and never ran. Ungated; the `bundle.go` adapter-import regression that triggered the audit is fixed.
- **`llms.txt` and `llms-full.txt` merged into main repo** (#1082, #1083) — main repo is now the single source of truth; website fetches at build time.
- ADRs 073, 088 added to `decisions/README.md` index; ADR-090 promoted from Proposed to Accepted (#1111, #1103, #1124).
- Small docs pass (#1115): poll-not-stream MCP wording corrected, README curl flag normalized, `vibew down --yes` documented, agent-doc reference fixed.

### Removed

- **Dead `SessionCheckerToIdentityProvider` adapter deleted** (#1106, #1126) — the adapter had no callers since v0.11.0 and was kept only as scaffolding. Removes ~120 LOC.

### Internal

- `internal/app/eject` coverage raised from 34.5% to 100% via table-driven tests (#1101, #1128).
- Five new ADRs landed this cycle: [ADR-088](decisions/adr-088-deploy-sh-local-run-convention.md) (deploy.sh local-run), [ADR-089](decisions/adr-089-bundle-image-health-tag-scoping-freshness-arch.md) (bundle image health/staleness/arch warn), [ADR-090](decisions/adr-090-le-rate-limit-preflight.md) (LE rate-limit preflight), [ADR-091](decisions/adr-091-ports-hygiene.md) (ports hygiene), [ADR-092](decisions/adr-092-caddy-handler-dependency-injection.md) (Caddy DI registry).

---

## [v0.16.0] — 2026-04-21

**Theme: `vibew deploy` is gone.**

Four retros converged on `vibew deploy` as the single largest source of user
friction (16 bugs across three retro cycles). This release retires the remote
SSH orchestration command entirely in favour of the purely-local
`vibew bundle` pipeline. One CLI command removed, ~8000 LOC deleted, and six
new ADRs landed ([082](decisions/adr-082-strict-config-merge-unknown-keys-fail-loudly.md),
[083](decisions/adr-083-acme-chain-hardening-email-preflight-buypass-removed.md),
[084](decisions/adr-084-doctor-port-ownership-via-vibewarden-health-signature.md),
[085](decisions/adr-085-vibew-bundle-compose-only.md),
[086](decisions/adr-086-sunset-vibew-deploy.md),
[087](decisions/adr-087-test-placement-contract-tests-and-architectural-invariants.md)).

**Migration recipe** (replaces `vibew deploy`):

```bash
vibew bundle
cd .vibewarden/bundle && ./deploy.sh user@host
```

> Note: earlier drafts of this recipe told users to `ssh user@host 'cd
> ~/bundle && bash deploy.sh'`. That form was inconsistent with the
> local-run script and has been corrected — see
> [ADR-088](decisions/adr-088-deploy-sh-local-run-convention.md).

See [`docs/guide/bundle-to-vps.md`](docs/guide/bundle-to-vps.md) for the
end-to-end walkthrough and [`docs/deploy-reference.md`](docs/deploy-reference.md)
for the breaking-change landing page.

### Breaking

- **`vibew deploy` removed** (#1051, #1063, #1071,
  [ADR-086](decisions/adr-086-sunset-vibew-deploy.md) + amendment). The remote
  SSH orchestration command — along with its `status` and `logs` subcommands
  — has been retired. `vibew deploy` is no longer a registered command;
  invoking it prints cobra's default `unknown command "deploy"` error and
  exits non-zero. ADR-086 originally staged the removal across two releases
  (sunset + one-release stub); the amendment recorded in #1063 collapses the
  stub into this same release so the "deploy is gone" messaging matches
  runtime behaviour. Use `vibew bundle` + `./deploy.sh user@host`
  (migration recipe above).
- **MCP deploy tools removed** (#1062, #1069,
  [ADR-086 §"MCP-server tools"](decisions/adr-086-sunset-vibew-deploy.md)).
  MCP tools `vibewarden_prepare_deploy`, `vibewarden_verify_deploy`, and
  `vibewarden_get_deploy_logs` are gone. Use the `vibew bundle` CLI directly
  (see [`docs/guide/bundle-to-vps.md`](docs/guide/bundle-to-vps.md)); an MCP
  tool wrapping `vibew bundle` is tracked in #1068.
- **`vibew validate` / `vibew bundle` reject unknown keys** (#1053, #1056,
  [ADR-082](decisions/adr-082-strict-config-merge-unknown-keys-fail-loudly.md)).
  Typos or removed keys in `vibewarden.yaml` or `vibewarden.production.yaml`
  (e.g. `tls.dmain: example.com`) now fail loudly with an error naming the
  file and the offending key. Previously such keys were silently dropped,
  masking typos and causing silent misconfiguration in production. The
  runtime loader (`vibewarden serve`) is unchanged — it still accepts unknown
  keys for forward-compat per ADR-065. If you relied on the silent-drop
  behaviour for scratch annotations, move them to YAML comments
  (`# staging cutover 2026-04-18`).
- **Buypass removed from the default `letsencrypt` fallback chain** (#1055,
  #1058, [ADR-083](decisions/adr-083-acme-chain-hardening-email-preflight-buypass-removed.md)).
  `provider: letsencrypt` no longer falls back to Buypass. Buypass's ACME
  directory currently returns `403 Forbidden`, so keeping it in the chain
  only wasted recovery time. Buypass remains available as explicit opt-in
  via `provider: buypass`; a `tls.acme.provider_deprecated` event is emitted
  at Init when selected. If you relied on the silent Buypass fallback, set
  `provider: buypass` explicitly or keep the default `letsencrypt` (which
  now falls through to ZeroSSL only when `tls.email` is set).

### Changed

- **ZeroSSL skipped from the default chain when `tls.email` is empty**
  (#1055, #1058, [ADR-083](decisions/adr-083-acme-chain-hardening-email-preflight-buypass-removed.md)).
  Previously `provider: letsencrypt` wired ZeroSSL into the chain
  unconditionally; ZeroSSL then rejected the order because EAB requires an
  email, surfacing as a transient issuance error. The default chain now
  degrades to single-issuer Let's Encrypt when email is absent, and emits a
  `tls.acme.chain_skipped` event naming `zerossl` +
  `reason=email_not_configured` so operators see why. Set `tls.email` to
  opt back into the two-issuer chain.
- **`vibew doctor` port/TLS/remote checks redesigned** (#1054, #1060,
  [ADR-084](decisions/adr-084-doctor-port-ownership-via-vibewarden-health-signature.md)).
  Port-ownership detection now probes `/_vibewarden/health` to distinguish a
  running `vibew dev` from a foreign process; TLS cert inspection performs a
  live TLS handshake instead of reading a hardcoded `server.crt` path;
  remote-container error rendering no longer leaks raw shell fragments.
- **Port-layer tests moved to adapters / architectural invariants** (#717,
  #1070, [ADR-087](decisions/adr-087-test-placement-contract-tests-and-architectural-invariants.md)).
  Contract tests now live with the adapter implementations they exercise;
  architectural invariants are enforced via dedicated test packages.
- **`theme-sync.js` ported into mkdocs `extra_javascript`** (#1074) so
  website regeneration is reproducible end-to-end.

### Added

- **`vibew bundle` command** (#1044, #1061,
  [ADR-085](decisions/adr-085-vibew-bundle-compose-only.md)) — generates
  Docker Compose deployment artifacts (`docker-compose.yml`,
  `vibewarden.yaml`, `.env`, `sample.env`, `deploy.sh`, `README.md`,
  `image.tar`) into `.vibewarden/bundle/` with no SSH, no remote docker, and
  no network calls. Replaces the `vibew deploy --dry-run` workflow for users
  who drive their own `scp`/`rsync`/CI pipeline. `.env` is preserved across
  re-runs via a defer-safe snapshot so a mid-run generator failure cannot
  clobber user edits.
- `vibew init --non-interactive` flag (#1065, #1066) — skips interactive
  prompts even when stdin is a TTY; primarily for CI / agent scripting. Also
  fixes the integration-test port flag and multisite-skip path.
- **Four new v1 structured log events for ACME chain observability** (#1055,
  #1058, [ADR-083](decisions/adr-083-acme-chain-hardening-email-preflight-buypass-removed.md)):
  - `tls.acme.chain_skipped` — emitted at plugin Init for every issuer
    evaluated and excluded from the default chain (payload: `provider`,
    `reason`, `primary_provider`).
  - `tls.acme.chain_configured` — emitted once at plugin Init with the
    resolved chain (payload: `primary_provider`, `resolved_chain`,
    `domain`).
  - `tls.acme.provider_deprecated` — emitted when `provider: buypass` is
    resolved (payload: `provider`, `reason`, `guidance`).
  - `tls.acme.chain_fallback` — reserved in the v1 schema for future use;
    emitted only once Caddy/certmagic exposes a stable issuer-transition
    hook (payload: `from_provider`, `to_provider`, `reason`, `domain`).

### Fixed

- **`vibew init` scaffold no longer suggests `example.com` as the TLS domain**
  (#1077, #1079). The production scaffold placeholder is now
  `app.yourcompany.com` and calls out that Let's Encrypt rejects RFC-2606
  reserved names. The `tls.domain is required` validation error for ACME
  providers was updated to the same guidance. Prevents the confusing
  `rejectedIdentifier` failure users hit when they copy-pasted the previous
  placeholder verbatim.
- **`vibew doctor` no longer flags a running sidecar as a port conflict**
  (#1054, #1060, [ADR-084](decisions/adr-084-doctor-port-ownership-via-vibewarden-health-signature.md)).
  When `vibew dev` is already running on the proxy port, doctor probes
  `/_vibewarden/health` and reports `[OK] Proxy port in use by local vibew
  dev (expected)` instead of `[FAIL] Proxy port 8443 is already in use`.
  Foreign processes continue to FAIL as before.
- **`vibew doctor` TLS cert check now inspects the live sidecar** (#1054,
  #1060, [ADR-084](decisions/adr-084-doctor-port-ownership-via-vibewarden-health-signature.md)).
  The self-signed cert check performs a live TLS handshake against the
  proxy and reads the leaf certificate from
  `tls.Conn.ConnectionState().PeerCertificates`, instead of looking for a
  hardcoded `server.crt` path on disk. When the sidecar is not reachable
  the check is WARN with `sidecar not reachable on <addr> — start 'vibew
  dev'`.
- **`vibew doctor` remote-container errors no longer leak raw shell
  fragments** (#1054, #1060, [ADR-084](decisions/adr-084-doctor-port-ownership-via-vibewarden-health-signature.md)).
  `checkRemoteContainerHealth` previously surfaced errors containing literal
  `2>/dev/null` and `|| docker-compose ps`. Errors are now rendered as a
  single clean line of the form
  `exit <code>: <first stderr line> (<hint>)` — for example
  `exit 127: docker: command not found; docker compose not installed on
  remote`.
- **Production override preserves every schema field** (#1053, #1056).
  `tls.email`, `tls.acme_ca`, `tls.cert_monitoring.*`, `server.host`, and
  any other field set only in `vibewarden.production.yaml` now reach the
  runtime `*config.Config`. Previously a hand-written allow-list silently
  dropped fields beyond `server.port`, `tls.enabled/provider/domain`,
  `log.level`, and `waf.mode`, breaking the ADR-078 promise that `tls.email`
  wires to the Caddy ACME issuer. The struct overlay now routes through the
  same YAML deep-merge that feeds the on-disk bundle.

### Removed

- **`vibew deploy` package + orchestration** (~8000 LOC) — rsync, remote
  docker, SSH health probing, drift detection, and the `status`/`logs`
  subcommands are all gone (#1051, #1063, #1064, #1071,
  [ADR-086](decisions/adr-086-sunset-vibew-deploy.md)).
- **5 production-only `vibew doctor` checks** removed as part of the deploy
  sunset: `checkSSHConnectivity`, `checkArchCompatibility`,
  `checkRemoteContainerHealth`, `checkDomainDNS`, `checkRemoteTLSCert`. The
  `--target` and `--ssh-key` flags on `vibew doctor` are gone; use
  `vibew tls status` for remote TLS expiry. (#1059, #1072)
- **MCP deploy tools** (`vibewarden_prepare_deploy`,
  `vibewarden_verify_deploy`, `vibewarden_get_deploy_logs`) removed from the
  MCP server (#1062, #1069).

### Documentation

- Main-repo docs audit removing stale deploy references (#1067, #1073).
- Companion website releases: [vibewarden.dev#92](https://github.com/vibewarden/vibewarden.dev/pull/92)
  (landing + root `llms-full.txt` cleaned) and
  [vibewarden.dev#93](https://github.com/vibewarden/vibewarden.dev/pull/93)
  (regenerated `docs/vibewarden/` with theme-sync.js).

### Known follow-ups (not in this release)

- LE rate-limit preflight (#1057)
- MCP bundle tool replacement (#1068)
- `vibew dev` stderr swallowing (#1075)
- `vibew init` positional arg (#1076)
- `vibew doctor` TLS expiry message (#1078)
- docker/docker CVE — deferred to a security patch release (#805)

---

## [v0.15.0] — 2026-04-20

### Features

- **ACME fallback chain** (#1026). `tls.provider: letsencrypt` now configures three
  ACME issuers (Let's Encrypt → ZeroSSL → Buypass). If one CA is rate-limited, Caddy
  tries the next automatically. New providers: `zerossl`, `buypass`, `letsencrypt-staging`.
- **`/_vibewarden/me` endpoint** (#1021). When `auth.mode: kratos`, the sidecar serves
  session info as JSON at `/_vibewarden/me`. Frontend JS can fetch user ID, email,
  verified status, and role without calling Kratos directly.
- **`vibew tls status`** (#1034). New CLI command inspects the remote TLS certificate
  via SSH — shows domain, issuer, validity dates, and days remaining.
- **`vibew doctor` improvements** (#1033). Suggests `vibew doctor` on deploy failure.
  New checks: architecture compatibility, ACME email for ZeroSSL, image tag consistency.
- **Architecture mismatch detection** (#1032). Deploy detects when the local build arch
  doesn't match the remote server and errors with a fix-it message.

### Fixes

- **`tls.email` wired to Caddy** (#1027). The ACME account email was accepted in config
  but silently dropped in single-site mode. Now properly passed to the Caddy issuer.
- **`vibew dev` stale container detection** (#1028). Detects and rebuilds stale or
  wrong-project containers instead of silently reusing them.
- **Deploy health check diagnostics** (#1029). Classifies failures into container
  unhealthy, TLS error, upstream unreachable, timeout, or unknown — with relevant
  Caddy log excerpts.
- **Deploy status/logs correct directory** (#1030). `vibew deploy status` and
  `vibew deploy logs` now derive the remote directory consistently with `vibew deploy`.
- **Deploy drift false positives** (#1031). Credential preservation runs before drift
  detection, and rsync uses `--checksum` instead of mtime. Deploy-owned files are
  categorized separately from user modifications.

### Documentation

- AGENTS-VIBEWARDEN.md: image tag convention, TLS config keys table, VPS deploy
  section with manual fallback, cross-architecture build guidance.
- Updated deploy-reference.md, troubleshooting.md, configuration.md, llms-full.txt.
- Added reply style guidelines to CLAUDE.md for briefer agent responses.

---

## [v0.14.0] — 2026-04-20

### Features

- **Role-based access control (RBAC)** via Kratos identity traits (#985, #1019).
  `X-User-Role` header set on all authenticated requests. Optional `auth.role_paths`
  config for path-based enforcement with HTTP 403 JSON responses.
- **Optional auth on public paths** (#984, #1017). Public paths now check session
  cookies and inject identity headers (`X-User-Id`, `X-User-Email`, `X-User-Verified`,
  `X-User-Role`) when a valid session exists — without blocking or redirecting.
- **Composite secret placeholders** (#994, #1020). Embed secrets in strings with
  `${secret://path/key}` syntax. Supports multiple placeholders per value,
  `value_template` on inject entries, and `$${...}` escaping for literal output.
- **`secret://` URI resolution in config** (#1008, #1014). Any string field in
  `vibewarden.yaml` supports `secret://path/key` URIs, resolved from the encrypted
  store at config load time.

### Improvements

- Consolidated CI: Build, Test, and Coverage merged into single "Build & Test" job (#1015).
- Pipeline status tracked via GitHub labels instead of comments (#1013).
- Dual review pipeline enforced: Reviewer + Writer agents review every PR (#1010, #1011, #1012).
- Reviewer and writer agents post inline PR comments and resolve threads on re-approval.
- Documentation diagrams migrated from ASCII to Mermaid (#1004, #1016).

### Fixes

- CSP inline styles and health check HTTP fallback during ACME cert acquisition (#1007).
- Preserve `.env` and `.credentials` on redeploy (#991, #992, #1005).
- Kratos URLs use `tls.domain` instead of localhost in production (#990).
- Kratos `ui_url` uses HTTPS when TLS is enabled (#982).
- File/directory permissions fixed to 644/755 for container readability (#988, #989).
- Deploy config merge order and OpenBao bootstrap check (#986, #987).
- `vibew add tls --domain` creates production YAML when missing (#986).

### Dependencies

- Bump `golang.org/x/crypto` to 0.50.0
- Bump `pgx/v5` to 5.9.2
- Bump `go-viper/mapstructure/v2` to 2.5.0

---

## [v0.13.1] — 2026-04-19

### Features

- **`vibew init --name`** (#959): set a project name for image tags, compose
  project names, and deploy directories. Eliminates cross-project Docker image
  cache collisions.
- **`vibew deploy --dry-run`** (#958): generate the deploy bundle and inspect it
  without SSH/rsync. Shows exactly what would land on the server.
- **`vibew status` shows WAF** (#960): status output now lists WAF (with mode),
  CORS, egress, and compression plugins when enabled.

### Bug Fixes

- **Deploy bundle merge order** (#953): the generator was overwriting the merged
  `vibewarden.yaml` with the unmerged base config. Fixed by writing the merged
  config after generation. Also: compose template now uses production port/TLS
  via `overlayProdConfig`, and health check probes the correct port.
- **Build context rsync excludes** (#953): `TransferExcluding` prevents the
  app source rsync from overwriting bundle files (vibewarden.yaml, compose,
  credentials).
- **Deploy compose `context: .`** (#952): deploy mode uses `context: .` instead
  of the dev-mode `../../.` relative path. Verified by artifact regression test.
- **Drift detection false positive** (#962): first deploy to empty remote no
  longer reports "files modified" for new-file entries.
- **`vibew add tls --domain`** (#954): no longer modifies base `vibewarden.yaml`
  — writes domain to production override only.
- **Sidecar DNS** (#956): compose template includes `dns: [1.1.1.1, 8.8.8.8]`
  for hosts with systemd-resolved.
- **`vibew init` hidden dirs** (#957): `.claude/` and `.git/` directories no
  longer trigger "not empty" error.
- **Project-scoped Docker image tags** (#955): compose project name derives from
  `--name` flag or directory name, preventing `vibewarden-app:latest` collision.
- **Artifact regression tests** (#963): 10 tests that verify generated file
  content — deploy compose context, production merge, upstream resolution, image
  naming, build context exclusion, drift detection, YAML field preservation.

### Documentation

- AGENTS-VIBEWARDEN.md includes Dockerfile guidance: Alpine requirement, port
  matching, Node.js and Go examples. (#961)

---

## [v0.13.0] — 2026-04-19

### Breaking Changes

- **Deploy redesign (ADR-075)**: `vibew deploy` now generates a complete deploy
  bundle locally at `.vibewarden/deploy/<env>/` — no `sed` or runtime patching on
  the remote. All config is resolved before transfer.
- **Environment separation**: `vibew init` now generates two files:
  `vibewarden.yaml` (local dev, self-signed TLS, port 8443) and
  `vibewarden.production.yaml` (production overrides: letsencrypt, port 443).
  `vibew deploy` merges the production override on top of the base config.
  **Never put production-only config in `vibewarden.yaml`.**
- **`vibew add tls --domain`** now writes to `vibewarden.production.yaml` instead
  of the base config.
- **`vibew restart`** now runs `docker compose up -d --force-recreate --build`
  instead of `docker compose restart` — Dockerfile changes are picked up
  automatically.

### Features

- **Local Docker image transfer** (#937): `vibew deploy` with a bare image name
  (no registry prefix) automatically transfers the locally-built image via
  `docker save | rsync | docker load`. No registry needed. (#950)
- **Deploy bundles** (#938): `.vibewarden/deploy/production/` contains every file
  needed to run on the remote — inspectable, portable, no magic. (#948)
- **Self-documenting production overrides**: `vibewarden.production.yaml` shows
  all config options as comments with default values. Uncomment what you need.
- **`vibew deploy --env`** flag for environment-scoped bundles (default:
  production).

### Bug Fixes

- **`vibew init` non-TTY** (#939): no longer dies with EOF when run without a
  terminal — defaults to empty description. (#947)
- **Healthcheck shell detection** (#940): `vibew build` warns when the app image
  has no `/bin/sh` (distroless/scratch). (#946)
- **`vibew status` diagnosis** (#942): shows container state, ACME errors, and
  letsencrypt local-dev hint instead of bare "Proxy unreachable." (#946)
- **`vibew dev` letsencrypt warning** (#943): warns when `tls.provider:
  letsencrypt` is used locally (ACME challenges can't reach localhost). (#946)
- **`vibew dev` sidecar verification** (#945): checks sidecar is running after
  compose up, shows logs on failure instead of printing false success. (#947)
- **Stale AGENTS-VIBEWARDEN.md** (#944): removed incorrect "vibew add waf does
  not exist" note, updated doctor limitation. (#947)

### Documentation

- ADR-075: deploy redesign with environment separation model.
- Updated getting-started, deploy-to-vps, llms-full.txt, AGENTS-VIBEWARDEN.md,
  and reference yaml for two-file model.

---

## [v0.12.1] — 2026-04-19

### Bug Fixes

- **CRITICAL: WAF and rate-limiting now enforce in multi-site mode** — plugin handlers
  were completely missing from the multi-site Caddy config. Per-site plugin registries
  are now created and handlers injected into each site's route chain.
  (#934, closes #925)
- **Deploy exits non-zero on health check timeout** — previously reported "Site deployed"
  even when the sidecar wasn't running. Now returns `ErrHealthCheck` and suggests
  `vibew doctor --target <host>` for diagnostics. (#933, closes #927)
- **`vibew restart` shows stderr and diagnostic hint** on failure instead of bare exit
  code. (#935, closes #928)
- **`vibew add tls --domain` updates existing TLS config** instead of saying "already
  enabled — nothing to do." (#935, closes #929)
- **Project-scoped Docker image names** — compose `name:` directive prevents stale image
  reuse across different VibeWarden projects. (#935, closes #930)

### Documentation

- Multi-site deployment section added to AGENTS-VIBEWARDEN.md template — documents
  `sites/` layout, upstream.host container naming, centralized TLS.
  (#935, closes #931)

---

## [v0.12.0] — 2026-04-18

### Features

- **Built-in AES-256-GCM encrypted secret store** — eliminates OpenBao dependency
  for common secret management. Zero external deps, stdlib crypto only.
  (#904, closes #899)
- **`vibew add waf`** subcommand for CLI parity with other plugins. Accepts
  `--mode detect|block`. (#922, closes #912)
- **`vibew doctor` enhanced** with local runtime checks (upstream reachability,
  TLS cert validity) and production checks (SSH connectivity, remote container
  health, domain DNS, TLS cert expiry). Auto-detects applicable checks.
  (#923, closes #913)

### Bug Fixes

- **WAF handlers in `vibew eject`** — previously missing from the Caddy route
  chain in eject output, leading to false "WAF not enforced" diagnosis.
  (#915, closes #906)
- **Deploy health check protocol** — now uses HTTPS with `-k` when TLS is
  enabled, was polling plain HTTP on port 443. (#919, closes #907)
- **Deploy drift detection** — `vibew deploy` detects hand-edited files on the
  server and requires `--force` to overwrite. (#920, closes #908)
- **`proxy.started` log accuracy** — emits per-site events with correct TLS,
  upstream, and security header values in multi-site mode. (#918, closes #909)
- **Multi-site deploy production fixes** — `app.build` rsync, network
  `external: true`, `upstream.host` rewrite from loopback to container name.
  (#921, closes #911)
- AI prompt templates: removed 'without confirmation' phrasing that triggered
  safety guardrails. (#903)

### Documentation

- Fixed non-existent CLI flags in `llms-full.txt`; added `init`, `wrap`, and
  `add` flag documentation. (#917, closes #910)
- Known limitations section added to `AGENTS-VIBEWARDEN.md` template and
  example. (#916, closes #914)
- Missing `package-lock.json` added to Next.js example. (#902, closes #897)

---

## [v0.11.0] — 2026-04-15

### Breaking changes

- **`auth.enabled` removed from `vibewarden.yaml`** (ADR-065). `auth.mode` is
  now the single source of truth for whether authentication is enabled. Set
  `auth.mode: "none"` to disable auth, or `auth.mode: "kratos" | "jwt" | "api-key"`
  to enable a strategy. Any presence of `auth.enabled` — even `false` — is
  rejected at config load with an actionable error pointing at ADR-065.
  Migration: delete the `auth.enabled` line; keep or set `auth.mode`.
  (#845, closes #816)
- **`vibew init` no longer accepts a positional name argument** (ADR-073). It
  always scaffolds in the current directory. Use `mkdir myapp && cd myapp &&
  vibew init` instead of `vibew init myapp`. The `--name` flag is also removed.
  (#895, closes #842)

### Features

- **Multi-app deployment** (epic #869, ADRs 068-072) — deploy multiple apps to
  the same VM with subdomain routing. Each app gets its own `vibewarden.yaml`,
  independent TLS certs, and per-site middleware. `vibew deploy` detects an
  existing VibeWarden instance and adds sites automatically without downtime.
  - Site domain model and multi-config loader (#875, closes #870)
  - Caddy multi-host route generation (#876, closes #871)
  - Deploy detection and multi-app orchestration (#877, closes #872)
  - Multi-site directory watcher and hot-reload service (#878, closes #873)
  - Multi-app CLI and serve entry point (#879, closes #874)
- **Language-aware Docker health check probes** — Python uses `python -c`, Node
  uses `node -e`, Go/Alpine uses `wget`. Eliminates missing-wget failures on slim
  images. (#886, closes #884)
- **MCP tool list generated at runtime** — `vibew mcp --help` always reflects
  all registered tools; the list can no longer drift from the live registry.
  (#835, closes #813)
- **Composition roots moved to `cmd/vibewarden/`** (ADR-067) — cleaner
  separation between wiring and domain logic. (#867, closes #809)
- **Ports layer consolidated** (ADR-064) — all port interfaces live under
  `internal/ports/`, reducing import fan-out. (#843, closes #818)

### Bug fixes

- Caddy auth handler modules now registered when `auth.mode: kratos` is set;
  previously crashed with `unknown field "cookie_name"`. (#885, closes #883)
- External TLS provider in multi-site mode no longer falls through to ACME.
  (#858, closes #823)
- YAML quoting in language-aware health check commands corrected. (#898, closes #898)
- `vibew generate` no longer requires a scaffolding marker to be present.
  (#881, closes #880)
- Docker build context fixed for generated compose files. (#859, closes #808)
- `errors.Is` used consistently for `http.ErrServerClosed` checks across all
  five serve paths. (#837, closes #814)
- OpenBao `tryOpenBao` and `tryDynamicCredentials` silent error masking removed;
  transport errors now propagate. (#830, closes #812) (#834, closes #832)
- `CertMonitor.Stop` double-close panic fixed by adding a sync.Once guard.
  (#858, closes #823)
- SSRF `privateRanges` moved from package-level `init()` to per-guard state,
  eliminating a data race. (#838, closes #815)
- OpenBao `NotFound` is now a sentinel error for clean `errors.Is` checks.
  (#830, closes #821)
- WAF defaults in `vibewarden.reference.yaml` corrected. (#828, closes #810)
- Scaffold tests isolated and repo safety check added (ADR-066). (#846, closes #844)
- Removed `.claude/CLAUDE.md` and `.cursor/rules` from scaffold file lists.
  (#829, closes #811)
- CLI help-text corrections for `plugins` and `secret generate` commands.
  (#868, closes #865, #866)
- `vibew init` docs aligned with `vibew wrap` in getting-started guide.
  (#841, closes #820)
- `--lang` flag removed; bare `vibew init` used everywhere in docs. (#857, closes #842)

### Infrastructure and dependencies

- Dependabot configured for gomod, pip, docker, and github-actions ecosystems.
  (#847)
- Integration test pipeline added: Tier 1 multi-site Host-header routing and
  Tier 3 Docker-in-Docker deploy test. (#889, #890, #891)
- 9 Dependabot PRs merged: Alpine 3.21 to 3.23, `actions/checkout@v6`,
  `actions/setup-go@v6`, `actions/upload-artifact@v7`,
  `docker/setup-qemu-action@v4`, `docker/setup-buildx-action@v4`,
  `golangci/golangci-lint-action@v9`, OTel exporters (CVE-2026-39882),
  `modernc.org/sqlite` bump. (#847-#856, #827)
- CI Trivy image scan and coverage gate stabilised on main. (#833)
- All agents upgraded to Opus 4.7. (#803)
- ADRs split into individual files under `decisions/`; 6 previously missing
  ADRs recovered. (#894)

### Documentation

- `vibew deploy`, `vibew upgrade`, `vibew migrate`, `vibew plugins`, and
  `vibew secret generate` commands documented. (#864, closes #817)
- `llms.txt` short-index added at repo root. (#860, closes #826)
- Sample `AGENTS-VIBEWARDEN.md` added to `docs/examples/`. (#861, closes #825)
- Install PATH hint and dead-upstream error example added to docs. (#863, closes #825)
- Reference YAML readers pointed at `example.yaml` first. (#839, closes #822)

---

## [v0.1.0] — 2026-03-28

First public release of the VibeWarden OSS core.
Single Go binary embedding Caddy. Zero-to-secure in minutes for vibe-coded apps.

### Core sidecar

- Embedded Caddy reverse proxy — programmatic config, no Caddyfile required
- Automatic TLS via Let's Encrypt, self-signed (dev), or external provider passthrough
- Per-path request body size limits
- W3C `traceparent` header propagation to upstream
- `trace_id` injected into JSON error responses
- OpenAPI 3.0 spec served at `/_vibewarden/openapi.json`
- Graceful degradation — sidecar stays up when optional backends (Kratos, OpenBao) are unavailable
- Project scaffold (`vibewarden init`) with profile-based Docker Compose generation

### Authentication

- [Ory Kratos](https://www.ory.sh/kratos/) session validation middleware
- Kratos flow proxy routes (`/self-service/*`) forwarded transparently
- Built-in auth UI pages: login, registration, account recovery, e-mail verification
- Social login (OIDC) with auto-selection of identity schema preset
- JWT/OIDC identity adapter with JWKS caching and configurable clock skew
- `auth.mode` config switch: `kratos` | `jwt` | `none`
- Identity provider port abstraction — swap backends without touching middleware
- Scoped API keys with path-based authorization
- API key validation middleware with OpenBao-backed storage and TTL cache
- `X-User-*` headers stripped at the Caddy layer to prevent client spoofing
- Configurable public-path bypass list

### Rate limiting

- In-memory token-bucket rate limiter (IP-based and user-based)
- Redis-backed rate limiter with graceful fallback to in-memory on Redis failure
- Per-path rate limiting configuration
- StateSync port abstraction with both in-memory and Redis adapters
- External Redis configuration with shared counters across replicas
- Per-route rate limiting on egress proxy routes

### Security

- Security headers plugin: `Strict-Transport-Security`, `X-Frame-Options`,
  `X-Content-Type-Options`, `Content-Security-Policy`, `Referrer-Policy`,
  `Permissions-Policy`
- CORS plugin with per-origin, per-method, and per-header configuration
- IP filter plugin: allowlist and blocklist with CIDR support
- Content-Type validation middleware (rejects mismatched or missing `Content-Type`)
- WAF rule engine with pattern detection for SQLi, XSS, path traversal, and more
- WAF middleware: `block` mode (reject request) and `detect` mode (log only)
- Audit event domain model with structured `AuditEvent` type
- Audit log sink adapters: JSON file, OTel logs, and multi-writer fan-out
- Audit events emitted from all security-relevant middleware
- Webhook delivery for audit events with retry and HMAC signing

### Secrets management

- OpenBao (HashiCorp Vault fork, Apache 2.0) integration
- Secret management plugin: read/write KV secrets at runtime
- `vibewarden secret get` and `vibewarden secret list` CLI commands
- `.env.template` generation with `vibewarden generate` for credential bootstrapping

### Observability

- Structured log events via `log/slog` with `schema_version`, `event_type`,
  `ai_summary`, and `payload` fields
- JSON Schema v1 for log events, published at `vibewarden.dev/schema/v1/event.json`
- Prometheus metrics adapter, metrics exposed at `/_vibewarden/metrics`
- OpenTelemetry SDK integration: metrics, logs, and traces under a single provider
- OTLP exporter with configurable endpoint and TLS
- OTel Collector in Docker Compose observability stack
- Jaeger / Grafana Tempo trace backend options
- HTTP tracing middleware with automatic span creation per request
- `trace_id` and `span_id` injected into slog context
- `slog` structured events bridged to OTel logs
- Grafana dashboards for request rates, error rates, latency, and upstream health
- Aggregate health endpoint at `/_vibewarden/health` — reports component and upstream status
- Active upstream health checker with configurable interval and thresholds
- Telemetry configuration guide and annotated example YAML

### Resilience

- Request timeout middleware (configurable per-path; returns `504` on breach)
- Circuit breaker middleware with half-open probe and configurable thresholds
- Retry middleware with exponential backoff and jitter
- Aggregate health endpoint combining all resilience signals

### Egress proxy

- Core egress proxy listener and request forwarding
- Domain types, ports, and config schema for egress routes
- Per-route header injection and stripping
- Per-route circuit breaker
- Per-route rate limiting
- Per-route timeout (`504`) and retry with exponential backoff
- Per-route mTLS client certificates
- Per-route secret injection via OpenBao
- SSRF protection and DNS resolution control (RFC 1918 blocking)
- TLS enforcement on egress routes with per-route override
- Request sanitisation and PII redaction before forwarding
- Request and response body size limits
- In-memory LRU response caching per route
- Egress response validation (status code allow-list, header assertions)
- Egress observability: tracing, Prometheus metrics, and structured logs
- Egress proxy wired into the plugin system (enable/disable via config)

### Developer experience

- `vibewarden init` — interactive project scaffold with opinionated defaults
- `vibewarden generate` — produces `docker-compose.yml` from `vibewarden.yaml`;
  includes app service, plugin-dependent services, observability stack, and
  credential generation via `.env.template`
- `vibewarden doctor` — pre-flight checks for config, TLS, and backend connectivity
- `vibewarden secret get / list` — read secrets from OpenBao at runtime
- Profile-based Docker Compose: `--profile observability`
- Demo app with Vulnerability Lab (SQLi, XSS, path traversal, and more)
- Production deployment guide, hardening checklist, and framework integration examples
- Rate limiting at scale guide with annotated Redis config reference
- Postgres deployment strategies guide with connection resilience config reference
- Identity providers and JWT/OIDC setup guide
- Social login setup guide

### CI / CD

- GitHub Actions CI pipeline: build, vet, test on every push and pull request
- goreleaser configuration with cross-compiled binaries and Docker image publishing
- Multi-arch Docker images published to `ghcr.io/vibewarden/vibewarden` for
  `linux/amd64` and `linux/arm64` via OCI manifest lists; works transparently on
  Apple Silicon, AWS Graviton, and other ARM64 hosts

---

[v0.18.1]: https://github.com/vibewarden/vibewarden/releases/tag/v0.18.1
[v0.18.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.18.0
[v0.17.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.17.0
[v0.16.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.16.0
[v0.15.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.15.0
[v0.14.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.14.0
[v0.13.1]: https://github.com/vibewarden/vibewarden/releases/tag/v0.13.1
[v0.13.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.13.0
[v0.12.1]: https://github.com/vibewarden/vibewarden/releases/tag/v0.12.1
[v0.12.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.12.0
[v0.11.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.11.0
[v0.1.0]: https://github.com/vibewarden/vibewarden/releases/tag/v0.1.0
