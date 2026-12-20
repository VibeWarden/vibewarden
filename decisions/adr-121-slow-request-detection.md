# ADR-121: Slow-request detection — `request.slow` event, `vibewarden_slow_requests_total`, and the first live metric in the Caddy chain

**Date**: 2026-12-20
**Issue**: [#483](https://github.com/vibewarden/vibewarden/issues/483)
**Status**: Accepted

## Context

Issue #483 asks for threshold-gated latency visibility: a configurable slow-request
threshold, an AI-readable `request.slow` log event when a request crosses it, and a
`vibewarden_slow_requests_total` counter, for both inbound and egress traffic.

The PM spec (comment on #483) states that `MetricsMiddleware`
(`internal/middleware/metrics.go`) "already records
`vibewarden_request_duration_seconds` for every request". **That is not true of the
running sidecar.** Verified against `main` at `12cf7b9`:

- `middleware.MetricsMiddleware` is referenced from exactly one non-test file — its
  own definition. It is never placed in `buildCatchAllHandlers`
  (`internal/adapters/caddy/config_build.go:45`) and the Caddy chain has no
  request-timing handler at all.
- `internal/adapters/caddy/runtime_services.go` has no `MetricsCollector` field, so
  `TimeoutHandler.metrics` and `RetryHandler.metrics` are declared, nil-guarded, and
  never assigned. `WAFEngineHandler` passes a literal `nil` collector with a stale
  comment claiming handlers "have no access to the metrics collector" (pre-ADR-092).
- `internal/plugins/egress/plugin.go` never sets `proxyCfg.Metrics`, so every
  `vibewarden_egress_*` series is dead as well.
- The only wiring of the metrics plugin's collector is `wireTLSMetricsCollector`
  (TLS cert-expiry gauge) and the upstream health probe.

So of the 16 methods on `ports.MetricsCollector`, only the TLS gauge and the upstream
health gauge are reachable in production. The `metrics_integration_test.go` scrape test
passes because it calls `collector.IncRequestTotal` by hand before scraping — a textbook
instance of the failure mode in memory `feedback_behavioral_test_for_silent_noops`.

This matters for #483 because a slow-request counter added to either of those two dead
paths would ship as a silent no-op. The design therefore closes the collector-wiring gap
as a prerequisite, and the new counter becomes the first metric actually emitted from the
Caddy handler chain, with a behavioural scrape test to prove it.

The PM spec left four open questions; all four are resolved below.

## Decision

A new config block `telemetry.slow_request`, a pure domain value object that resolves the
effective threshold, one new `request.slow` event type, one new counter, and two emit
sites: a new `vibewarden_slow_request` Caddy handler placed second in the catch-all chain
(inbound) and `recordEgressSuccess` (egress). The metrics collector is published through
`RuntimeServices` and into the egress plugin so both sites can increment it.

### Resolution of the PM open questions

1. **Egress double-logging** — emit a *distinct* `request.slow` event, do not fold a
   `slow: true` field into `egress.response`. Two reasons: the acceptance criterion names
   `event_type = request.slow` for egress too, and the v1 schema freeze
   (`docs/schema-evolution.md`) forbids adding a field to an existing payload without a
   v2 bump — `payload_egress_response` carries `"additionalProperties": false` and a
   locked `required` set. A slow egress call therefore emits `egress.response` (info) and
   `request.slow` (medium). The PM spec's own out-of-scope list already forbids modifying
   `egress.response`.
2. **Metric label naming** — one counter, three always-present attributes: `scope`
   (`inbound`|`egress`), `method`, and `target`. `target` carries the normalised path
   pattern for `scope="inbound"` and the route name for `scope="egress"`. A single key
   avoids emitting two different attribute-key sets under one metric name, which produces
   inconsistent series shapes in the Prometheus exporter. `threshold` is **not** a label:
   it is config, and per-path overrides plus hot reload would churn series. The threshold
   lives in the event payload.
3. **Per-path override shape** — one `overrides` list whose entries carry *either* `path`
   (inbound prefix, longest-prefix wins, mirroring `body_size.overrides`) *or* `route`
   (egress route name, exact match). Exactly one of the two is required per entry.
4. **Category** — `CategoryNetwork`. A new `performance` category value was considered
   and rejected: `category` is a top-level envelope enum in `schema/v1/event.json` and
   the v1 evolution policy only authorises adding new *event types*, not extending
   envelope enums. Revisit in v2.

Severity is `SeverityMedium`, per the PM spec's reasoning (`warn` is not one of the five
enum values). `Outcome` is left empty: `request.slow` is an observation, not an
enforcement decision — `upstream.timeout` sets no outcome either.

#### Config

```yaml
telemetry:
  slow_request:
    enabled: true          # default true
    threshold: "5s"        # default "5s"
    overrides:
      - path: "/api/export"   # inbound URL path prefix
        threshold: "30s"
      - route: "openai"       # egress route name
        threshold: "60s"
```

Placed under `telemetry:` rather than a new top-level key: the feature produces only
telemetry (an event and a counter) and enforces nothing, and the epic is
`epic:observability`. `telemetry.enabled: false` therefore also silences it, which is the
intended semantics.

Per-route egress overrides are not a nice-to-have. The global 5s default would otherwise
fire `request.slow` on essentially every LLM egress call.

Defaults go in `setDefaults` (`internal/config/config.go`):
`telemetry.slow_request.enabled: true`, `telemetry.slow_request.threshold: "5s"`,
`telemetry.slow_request.overrides: []`. `MigrateLegacyMetrics`
(`internal/config/migrate.go`) assigns only `Enabled`, `PathPatterns` and
`Prometheus.Enabled`, so the legacy `metrics:` migration cannot clobber the new block —
no change needed there, but the dev must confirm with a test.

#### Domain model changes

New package `internal/domain/latency` (zero external imports, like every other
`internal/domain/*` package):

```go
// PathThreshold / RouteThreshold are immutable override entries.
type PathThreshold  struct { Prefix string; Threshold time.Duration }
type RouteThreshold struct { Route  string; Threshold time.Duration }

// Thresholds is an immutable value object. The zero value never reports slow.
type Thresholds struct { /* unexported */ }

func NewThresholds(global time.Duration, paths []PathThreshold, routes []RouteThreshold) Thresholds

// Verdict is the result of one evaluation.
type Verdict struct { Slow bool; Threshold time.Duration }

func (t Thresholds) EvaluatePath(path string, d time.Duration) Verdict
func (t Thresholds) EvaluateRoute(route string, d time.Duration) Verdict
```

Rules, all pure and table-testable:

- `EvaluatePath` picks the longest matching `Prefix`, else the global threshold.
- `EvaluateRoute` picks the exact `Route` match, else the global threshold.
- A resolved threshold `<= 0` means "never slow" — `Verdict{Slow: false}`. This is what
  makes the zero value safe and what a disabled block degrades to.
- `Verdict.Threshold` is the resolved threshold, so the caller never re-resolves it for
  the payload.

New event in `internal/domain/events/slow_request.go`:

```go
const EventTypeRequestSlow = "request.slow"

const (
    SlowScopeInbound = "inbound"
    SlowScopeEgress  = "egress"
)

type SlowRequestParams struct {
    Scope            string  // SlowScopeInbound | SlowScopeEgress
    Method           string
    Path             string  // inbound only; "" for egress
    Route            string  // egress only; "" for inbound
    DurationSeconds  float64
    ThresholdSeconds float64
    RequestID        string
    TraceID          string
}

func NewRequestSlow(params SlowRequestParams) Event
```

Produces `Severity: SeverityMedium`, `Category: CategoryNetwork`,
`Actor{Type: ActorTypeSystem}`, `Resource` = `{http_endpoint, path, method}` for inbound
and `{egress_route, route, method}` for egress, `TriggeredBy: "slow_request_handler"` /
`"egress_proxy"`, and a payload with **all six** keys always set:

```
scope, method, path, route, duration_seconds, threshold_seconds
```

All six are `required` in the schema and always emitted (empty string for the
inapplicable one of `path`/`route`). Under the v1 freeze a `required` set is locked and a
*new optional field needs a v2 bump*, so emitting both keys from day one is the only
shape that leaves room to grow. `request_id` and `trace_id` ride in the envelope
(`Event.RequestID`, `Event.TraceID`) as every other event does — they are **not**
duplicated into the payload, and `payload.additionalProperties: false` would reject them
there.

`ai_summary` (≤ 200 chars), inbound form:
`Slow inbound request: GET /api/export took 7.412s, over the 5.000s threshold`
egress form:
`Slow egress request: POST via route "openai" took 62.100s, over the 60.000s threshold`

#### Ports (interfaces)

One method added to `ports.MetricsCollector` (`internal/ports/metrics.go`):

```go
// IncSlowRequest increments the vibewarden_slow_requests_total counter.
// Parameters:
//   - scope: "inbound" or "egress"
//   - target: normalised path pattern for inbound ("/users/:id"), route name
//     for egress ("openai"); "unmatched" for an unmatched egress route
//   - method: HTTP method
IncSlowRequest(scope, target, method string)
```

One field added to `ports.ProxyConfig` (`internal/ports/proxy.go`):

```go
// SlowRequest configures threshold-gated slow-request detection.
SlowRequest SlowRequestConfig

type SlowRequestConfig struct {
    Enabled        bool
    Threshold      time.Duration
    PathOverrides  []SlowRequestPathOverride   // {Path string; Threshold time.Duration}
    RouteOverrides []SlowRequestRouteOverride  // {Route string; Threshold time.Duration}
}
```

The single YAML `overrides` list is split into two typed slices at the ports boundary, so
no consumer re-inspects which of `path`/`route` was set.

One field added to `caddy.RuntimeServices`:

```go
// MetricsCollector records counters from inside the Caddy handler chain.
// Nil-safe: handlers must skip the metric when it is nil.
MetricsCollector ports.MetricsCollector
```

No new interface is introduced. The threshold resolver is a value object, not a port —
it does no I/O.

#### Adapters

- **`internal/adapters/caddy/slow_request_handler.go`** (new) — `SlowRequestHandler`,
  Caddy module `http.handlers.vibewarden_slow_request`, registered in `init()` exactly
  like `BodySizeHandler`. `Provision` → `ProvisionWith(currentServices())` reads
  `Logger`, `EventLogger` and `MetricsCollector`. `ServeHTTP` times
  `next.ServeHTTP(w, r)` and, on a slow verdict, emits the event and increments the
  counter. `buildSlowRequestHandlerJSON(cfg ports.SlowRequestConfig)` serialises the
  threshold set (as `*_ms` integers, so the JSON config stays exact) plus the metrics
  `path_patterns` needed for label normalisation.
- **`internal/adapters/caddy/config_build.go`** — insert the handler **second** in
  `buildCatchAllHandlers`, immediately after `buildUserHeaderStripHandler()` and before
  `ResponseHeaders`/`AdminAuth`, so the measured span covers every downstream handler and
  the reverse proxy. Update the chain-order doc comment.
- **`internal/adapters/caddy/runtime_services.go`** — add the `MetricsCollector` field.
- **`internal/adapters/caddy/timeout_handler.go`, `retry_handler.go`,
  `waf_engine_handler.go`** — assign `services.MetricsCollector` in `ProvisionWith` and
  pass it to `middleware.WAFMiddleware` instead of `nil`; delete the stale "no access to
  the metrics collector" comment. Three one-line changes that bring
  `vibewarden_upstream_timeouts_total`, `vibewarden_upstream_retries_total` and
  `vibewarden_waf_detections_total` to life. In scope because it is the same plumbing
  this issue has to lay anyway.
- **`internal/adapters/metrics/otel.go`** — add the `slowRequests` `Int64Counter`
  (`vibewarden_slow_requests_total`) and `IncSlowRequest`. The normalised inbound
  `target` is produced by the handler via the path patterns it was given, not by the
  adapter, matching how `IncRequestTotal` receives an already-normalised
  `pathPattern`.
- **`internal/adapters/metrics/noop.go`** — no-op `IncSlowRequest`.
- **`internal/adapters/egress/proxy.go`** — add `SlowRequest latency.Thresholds` to
  `ProxyConfig` and `func (p *Proxy) SetMetrics(mc ports.MetricsCollector)`, documented
  as "must be called before Start; the Start goroutine establishes the happens-before".
  This mirrors `tlsplugin.SetMetricsCollector`, which already mutates `monitor.metrics`
  post-`Init`.
- **`internal/adapters/egress/proxy_forward.go`** — in `recordEgressSuccess`, after the
  existing metric/event block, evaluate the route verdict against `duration` and emit
  `request.slow` + `IncSlowRequest`. Deliberately **not** added to `recordEgressError`:
  a failed call already emits `egress.error` at `high`, and a second medium event for the
  same failure is noise.
- **`internal/middleware/tracing.go`** — add exported
  `TraceIDFromContext(ctx) string` (valid span's trace ID, else `""`), so the new handler
  does not re-implement the branch already inside `CorrelationID`.

#### Application service

No new application service. This is a request-path concern with no use-case
orchestration: config → ports → handler. The only app-layer work is translation, which
lives where the existing translations live:

- `cmd/vibewarden/wiring_serve_helpers.go` — `buildSlowRequestPortsConfig(cfg)` parses
  the duration strings (defensive fallback to disabled on a parse error, exactly like
  `buildBodySizePortsConfig`), and `buildRuntimeServices` extracts the collector from the
  metrics plugin (the `Collector() ports.MetricsCollector` type assertion already used
  for the health probe) and puts it in `RuntimeServices`.
- `cmd/vibewarden/wiring_serve.go` — rename `wireTLSMetricsCollector` to
  `wireMetricsCollector` and extend it to call `egressPlugin.SetMetricsCollector(c)`
  alongside the TLS plugin. It already runs after `InitAll` and before `StartAll`, which
  is the required window for both.
- `internal/plugins/egress/plugin.go` — `SetMetricsCollector` forwarding to
  `p.proxy.SetMetrics`, and `Config.SlowRequest` threaded into `proxyCfg.SlowRequest`.
- `internal/plugins/builtin_helpers.go` — carry the thresholds into
  `egressplugin.Config`.
- `internal/app/eject/eject.go` — `buildSlowRequestConfig`, so an ejected Caddyfile
  carries the same handler (it already mirrors `BodySize`).

#### File layout

New:

```
internal/domain/latency/thresholds.go
internal/domain/latency/thresholds_test.go
internal/domain/events/slow_request.go
internal/domain/events/slow_request_test.go
internal/adapters/caddy/slow_request_handler.go
internal/adapters/caddy/slow_request_handler_test.go
internal/adapters/caddy/slow_request_integration_test.go   // //go:build integration
decisions/adr-121-slow-request-detection.md
```

Modified:

```
internal/config/telemetry.go                 # SlowRequestConfig + validateTelemetry rules
internal/config/config.go                    # setDefaults entries
internal/config/telemetry_test.go (or config_test.go)
internal/ports/metrics.go                    # IncSlowRequest
internal/ports/proxy.go                      # SlowRequestConfig on ProxyConfig
internal/adapters/metrics/otel.go            # counter + IncSlowRequest
internal/adapters/metrics/noop.go
internal/adapters/caddy/runtime_services.go  # MetricsCollector field
internal/adapters/caddy/config_build.go      # chain insertion + doc comment
internal/adapters/caddy/timeout_handler.go   # assign services.MetricsCollector
internal/adapters/caddy/retry_handler.go     # assign services.MetricsCollector
internal/adapters/caddy/waf_engine_handler.go# pass collector, drop stale comment
internal/adapters/egress/proxy.go            # ProxyConfig.SlowRequest + SetMetrics
internal/adapters/egress/proxy_forward.go    # emit in recordEgressSuccess
internal/middleware/tracing.go               # TraceIDFromContext
internal/plugins/egress/plugin.go            # SetMetricsCollector + config thread
internal/plugins/egress/config.go            # SlowRequest thresholds
internal/plugins/builtin_helpers.go          # config translation
internal/app/eject/eject.go                  # buildSlowRequestConfig
internal/mcp/schema_registry.go              # "request.slow" entry
internal/mcp/schema_registry_test.go         # event-type coverage list
cmd/vibewarden/wiring_serve.go               # wireMetricsCollector
cmd/vibewarden/wiring_serve_helpers.go       # builders + RuntimeServices
schema/v1/event.json                         # payload_request_slow + if/then
schema/v1/schema_validate_test.go            # sample event
internal/schema/v1/schema_test.go            # sample event
vibewarden.reference.yaml                    # telemetry.slow_request block
docs/ai-log-schema.md                        # event table row + example
docs/observability.md                        # metric row + config section
llms-full.txt                                # metric table row
CHANGELOG.md                                 # [Unreleased]
```

#### Sequence

Inbound:

1. Client request reaches the catch-all route. `vibewarden_user_header_strip` runs.
2. `SlowRequestHandler.ServeHTTP` is entered. If `!Enabled`, or
   `middleware.IsUpgradeRequest(r)`, it tail-calls `next.ServeHTTP(w, r)` and returns —
   no timing, no allocation.
3. Otherwise `start := time.Now()`, then `err := next.ServeHTTP(w, r)`.
4. The rest of the chain and the reverse proxy run; `next.ServeHTTP` returns once the
   response body has been written.
5. `elapsed := time.Since(start)`; `v := h.thresholds.EvaluatePath(r.URL.Path, elapsed)`.
6. If `!v.Slow`, return `err` unchanged.
7. If slow: build `events.NewRequestSlow(...)` with
   `Path: r.URL.Path`, `RequestID: r.Header.Get("X-Request-ID")`,
   `TraceID: middleware.TraceIDFromContext(r.Context())`, and `Log` it best-effort
   (an error goes to `h.logger.Error`, never to the response).
8. `h.metrics.IncSlowRequest("inbound", h.normalizePath(r.URL.Path), r.Method)` when the
   collector is non-nil.
9. Return the original `err` from step 3, untouched.

Egress:

1. `Proxy.forward` completes the retry loop and computes `duration`.
2. `recordEgressSuccess` emits the existing `egress.response` event and egress metrics.
3. `v := p.cfg.SlowRequest.EvaluateRoute(routeName, duration)`.
4. If `v.Slow`: emit `request.slow` with `Scope: egress`, `Route: routeName`,
   `TraceID: traceIDFromContext(ctx)`, then
   `IncSlowRequest("egress", routeName, req.Method)`.
5. Control flow and the returned response are unchanged in every case.

#### Error cases

| Case | Handling |
|---|---|
| Unparsable / zero / negative `threshold` | `config.Validate` error: `telemetry.slow_request.threshold: invalid duration "5x"` / `must be > 0`. `vibew validate` and `vibew bundle` reject. Validated whenever the string is non-empty, including when `enabled: false`, so a typo in a disabled block is still caught. |
| Override with neither or both of `path`/`route` | `telemetry.slow_request.overrides[i]: exactly one of path, route is required`. |
| Override with missing / bad / non-positive `threshold` | `telemetry.slow_request.overrides[i].threshold: ...`. |
| Duplicate `path` or `route` across overrides | Validation error — resolution must be deterministic. |
| Parse failure at wiring time (post-validation) | `buildSlowRequestPortsConfig` returns a disabled config; detection is off rather than wrong. Same defensive pattern as `buildBodySizePortsConfig`. |
| `EventLogger` nil | Skip the event, still increment the counter. |
| `MetricsCollector` nil | Skip the counter, still emit the event. |
| `EventLogger.Log` returns an error | `logger.Error`, response unaffected. The event is not retried. |
| Protocol upgrade (WebSocket, h2c) | Declined at step 2. A WebSocket held open for hours would otherwise emit `request.slow` on every disconnect. See ADR-118. |
| Streaming / SSE response | **Not** excluded — a long-lived `text/event-stream` on the catch-all route *will* be reported slow when it closes. Documented in `docs/observability.md` with the remedy (a per-path override on the streaming path). Content-type is not knowable at step 2 and the handler deliberately does not wrap the writer to find out. |
| `next.ServeHTTP` returns an error | Timing and emission still happen; the original error is returned unchanged at step 9. |
| Egress transport error | No `request.slow`; `egress.error` already covers it. |

#### Test strategy

Unit, no mocks beyond the two existing nil-able sinks:

- `internal/domain/latency/thresholds_test.go` — table-driven: longest-prefix wins, exact
  route match, fallback to global, non-positive threshold never slow, zero value never
  slow, duration exactly equal to the threshold is **not** slow (strictly greater).
- `internal/domain/events/slow_request_test.go` — both scopes: all six payload keys
  present with the right types, severity `medium`, category `network`, envelope
  `request_id`/`trace_id` populated, `ai_summary` ≤ 200 chars, `event_type` matches the
  schema pattern.
- `internal/config` — valid block parses; each error case in the table above produces the
  exact message; defaults land when the block is absent; `MigrateLegacyMetrics` with a
  customised legacy `metrics:` block leaves `slow_request` intact.
- `internal/adapters/caddy/slow_request_handler_test.go` — a `next` that sleeps past the
  threshold emits exactly one event with the expected payload; a fast `next` emits none;
  an upgrade request emits none even when slow; nil `EventLogger` and nil
  `MetricsCollector` each degrade without panicking; the error from `next` is propagated
  verbatim; `buildSlowRequestHandlerJSON` round-trips through
  `json.Marshal`/`Unmarshal` into the handler config.
- `internal/adapters/egress` — extend `egress_observability_test.go`: a route whose
  upstream exceeds the threshold produces `egress.response` **and** `request.slow`; under
  the threshold produces only `egress.response`; a transport error produces no
  `request.slow`; a per-route override beats the global threshold.
- `internal/adapters/metrics/otel_test.go` — `IncSlowRequest` appears in the scrape with
  the three expected attributes.

Integration (`//go:build integration`), and this is the part that must not be skipped —
memory `feedback_artifact_tests` and `feedback_behavioral_test_for_silent_noops`:

- `internal/adapters/caddy/slow_request_integration_test.go` — start Caddy with a
  deliberately slow upstream and a real `OTelAdapter` behind
  `/_vibewarden/metrics`, drive one real request through the proxy, then **scrape the
  endpoint and assert `vibewarden_slow_requests_total` is present with
  `scope="inbound"`**. Unlike `metrics_integration_test.go`, the test must not touch the
  collector directly — the whole point is to prove the chain wiring, not the adapter.

A structural test asserting "the config JSON contains a `vibewarden_slow_request` entry"
is not sufficient on its own and must not be the only coverage of the chain insertion.

#### New dependencies

None. Everything used here is already vendored: Go stdlib (`time`, `net/http`),
`caddyserver/caddy/v2` (Apache 2.0), `go.opentelemetry.io/otel` (Apache 2.0),
`spf13/viper` (MIT), and for tests `santhosh-tekuri/jsonschema/v6` (Apache 2.0).

## Consequences

**Positive**

- The threshold-crossing signal is a genuinely new capability: the existing duration
  histogram (once it works) requires a Prometheus recording rule plus an alerting rule to
  get the same answer, and gives an agent reading logs nothing at all.
- Closing the collector-wiring gap turns four dead metrics
  (`upstream_timeouts_total`, `upstream_retries_total`, `waf_detections_total`, and all
  `egress_*` series) live as a side effect, with `RuntimeServices.MetricsCollector` as
  the single documented route for any future handler that needs a counter.
- The handler does not wrap `http.ResponseWriter`. It needs only a clock, so it sidesteps
  the entire `Unwrap`/`Flush`/`Hijack` wrapper hazard class that ADR-118 and
  `test/architecture/response_writer_flush_test.go` exist to police.
- The threshold resolver is a pure value object, so the interesting logic is covered by
  table tests with no HTTP, no Caddy, and no clock skew.

**Negative / accepted trade-offs**

- A new handler sits in the hot path for every inbound request. Cost when enabled is one
  `time.Now`, one `time.Since` and a prefix scan over a short slice; when disabled it is
  one bool check and a tail call.
- No sampling, by explicit requirement. An app that is uniformly slower than its threshold
  emits one `medium` event per request. The mitigations are per-path overrides and
  raising the global threshold; both are documented. If this proves noisy in practice,
  rate-limiting the emission is a follow-up, not a v1 feature.
- Long-lived streaming responses on the catch-all route are reported slow on close. Only
  upgrades are excluded, because content type is unknowable before the response starts.
- `scope`/`target` on the counter is one label scheme covering two namespaces. A consumer
  must filter on `scope` before comparing `target` values.
- Adding `IncSlowRequest` to `ports.MetricsCollector` is a breaking interface change for
  every implementer: `OTelAdapter`, `NoOpMetricsCollector`, and the fakes in roughly
  eleven `_test.go` files across `internal/middleware`, `internal/plugins/tls`,
  `internal/adapters/{metrics,egress,health,resilience,caddy}` and `test/benchmarks`.
  Unavoidable without a second interface, which would be worse.

**Explicitly out of scope, filed separately**

- `middleware.MetricsMiddleware` remains unwired, so `vibewarden_requests_total` and
  `vibewarden_request_duration_seconds` stay dead. Fixing that needs a
  status-code-capturing `ResponseWriter` wrapper in the chain (`Unwrap` + `Flush` +
  upgrade transparency), which is its own decision. The PM spec's out-of-scope list also
  forbids touching the histogram here.
- `middleware.RequestIDMiddleware` is unwired too, so `request_id` on `request.slow` is
  populated only when the client supplies `X-Request-ID`. Same follow-up.
- `llms-full.txt`'s "Event types" list (lines ~1338-1348) is fiction — `request.completed`,
  `auth.allowed`, `auth.blocked`, `rate_limit.blocked`, `waf.detected`, `egress.allowed`
  are not emitted by any constructor in `internal/domain/events/`. This issue adds the
  metric-table row only; correcting that list is a docs task of its own.
