# ADR-118: Upgrade-transparency invariant for the Caddy handler chain — `resilience.timeout` and `resilience.retry` must not touch an upgrade request, and kratos-mode auth answers an upgrade with 401

**Date**: 2026-12-19
**Issue**: #1521
**Status**: Accepted

## Context

#512 shipped `docs/websockets.md` and nothing else: its own acceptance criterion
"Test WebSocket proxy pass-through" was never satisfied. On current `main` (56cd28d)
no test anywhere performs an HTTP `Upgrade` handshake through the sidecar, and no
`Hijack` implementation exists in `internal/adapters/caddy/`. Whether an upgrade
survives VibeWarden's own middleware chain had only ever been assumed.

#1526 made that assumption riskier, not safer: it changed exactly the
response-writer-wrapping machinery an upgrade's hijack depends on (adding
`Flush()`/`Unwrap()` forwarding to fix SSE buffering) without checking the hijack path.

The PM spec on #1521 raised three open questions. All three are resolved here, and
answering question 1 turned up two production defects plus one documentation
falsehood, which this ADR rules in scope per the spec's own criterion 4.

### Open question 1 — how does Caddy reach `Hijack()`?

**Resolved by reading `caddyserver/caddy/v2@v2.11.9`.** In
`modules/caddyhttp/reverseproxy/streaming.go`, `handleUpgradeResponse` does:

```go
rw.WriteHeader(res.StatusCode)          // 101
conn, brw, hijackErr = http.NewResponseController(rw).Hijack()
if errors.Is(hijackErr, http.ErrNotSupported) {
    // logs "can't switch protocols using non-Hijacker ResponseWriter" and returns
```

`http.ResponseController.Hijack` walks the `Unwrap() http.ResponseWriter` chain,
stopping at the first wrapper that implements `http.Hijacker`. So #1526's `Unwrap()`
additions **did** transitively fix `Hijack()` for every wrapper that got one:

| Wrapper | Declares `Unwrap()` | Hijack reachable |
|---|---|---|
| `caddy.captureResponseWriter` (circuit breaker) | yes | yes |
| `caddy.timeoutResponseWriter` (timeout) | yes | yes |
| `middleware.accessLogResponseWriter` | yes | yes |
| `middleware.metricsResponseWriter` | yes | yes |
| `middleware.tracingResponseWriter` | yes | yes |
| Caddy's own `encode` `responseWriter` | yes (upstream) | yes |
| **`caddy.retryResponseWriter`** | **no** | **no** |
| **`middleware.bufferingResponseWriter`** (egress response validation) | **no** | **no** |

The two misses share a cause: the architectural invariant test
`test/architecture/response_writer_flush_test.go` only inspects structs that
*embed* `http.ResponseWriter`. Both of these hold a *named* field
(`underlying http.ResponseWriter`), so they were never checked.

`bodysize`, `ratelimit`, `waf_engine`, `ipfilter`, `auth`, `identity_headers`,
`api_key`, `jwt_bearer` and the header-strip handler do not wrap the writer at all
and are upgrade-transparent by construction.

### Open question 2 — can `resilience.retry` coexist with an upgrade route?

**No.** `RetryHandler.ServeHTTP` skips only non-idempotent methods — and a WebSocket
handshake is a `GET`. So with `resilience.retry.enabled: true` every upgrade is routed
through `retryResponseWriter`, which implements neither `Hijacker` nor `Unwrap`.
Caddy's hijack therefore returns `http.ErrNotSupported`, `handleUpgradeResponse`
returns without tunnelling, `next.ServeHTTP` returns `nil`, `buf.status` is `101`
(not in `retry_on`), and `buf.flush()` commits a `101 Switching Protocols` to the
client **with no tunnel behind it**. The client completes the handshake and then
hangs forever. That is strictly worse than a clean failure.

Adding `Unwrap()` to `retryResponseWriter` would be the *wrong* fix: it would let
`Hijack()` reach the real connection while the buffered `101` is still sitting in
`rw.body`, so the upstream's frames would be written to a socket on which no
response line was ever sent. A writer that buffers by design must stay deliberately
opaque; the handler in front of it must decline the request class it cannot serve.

### Also found — `resilience.timeout` kills every WebSocket after 30 s

`resilience.timeout` defaults to `"30s"` (`internal/config/config.go:464`) and
`buildCatchAllHandlers` installs the handler whenever it is `> 0`, so it is on in
every default install. `TimeoutHandler.ServeHTTP` derives `context.WithTimeout` and
hands it to the request. Caddy's `handleUpgradeResponse` then runs:

```go
go func() {
    select {
    case <-req.Context().Done():
    case <-backConnCloseCh:
    }
    backConn.Close()
}()
```

The deadline timer fires on its own schedule regardless of the handler still being
blocked in the tunnel, so **every WebSocket connection on a default configuration is
torn down after 30 seconds.** `docs/websockets.md` lines 59-69 state the opposite:
"HTTP request timeouts configured in VibeWarden do **not** apply to established
WebSocket connections." That section is false and misleads users into debugging their
app for a sidecar-caused disconnect. (Line 123 of the same file states the timeout
correctly for SSE, so the file contradicts itself.)

`server.write_timeout` is *not* a second cause: Go's `conn.hijackLocked()` calls
`rwc.SetDeadline(time.Time{})`, clearing listener deadlines on hijack.

### Spec contradiction — kratos mode answers with 302, not 401

The spec's acceptance criterion 2 requires a plain `401`, and `docs/websockets.md`
line 42 and line 151 both promise `401`. `AuthHandler.ServeHTTP` actually issues
`http.Redirect(w, r, h.Config.LoginURL, http.StatusFound)` on a missing or invalid
cookie for any non-public path. For a browser `WebSocket` constructor a 302 is
useless: the WebSocket API does not follow redirects and fails the connection with an
opaque error carrying no status, so the app cannot tell "not logged in" from "server
down". The documented contract is the correct one and the code is the outlier.

## Decision

Establish **upgrade transparency** as a chain-wide invariant, fix the two handlers
that violate it, align kratos-mode auth with its documented 401 contract, and
back all of it with a regression test that performs a real handshake.

An upgrade request is identified from request headers alone, before the upstream is
contacted: `Connection` contains the `Upgrade` token (comma-separated,
case-insensitive) **and** `Upgrade` is non-empty. This is the same predicate Caddy
uses (`upgradeType`, `httpguts.HeaderValuesContainsToken`).

### Domain model changes

None. Upgrade detection is an HTTP-protocol concern, not a domain concept; no new
entity, value object or domain event.

### Ports (interfaces)

None. The predicate is a pure function over `*http.Request`, not I/O, so it does not
earn a port. This follows the existing precedent of `middleware.ExtractClientIP` and
`middleware.FlushResponseWriter`.

### Adapters

Three existing Caddy adapter modules change behaviour. No new adapter.

### Application service

None. This is entirely inside the Caddy adapter plus one shared middleware helper.

### File layout

New:

- `internal/middleware/upgrade.go` — `IsUpgradeRequest(r *http.Request) bool`, plus
  a package comment recording the invariant.
- `internal/middleware/upgrade_test.go` — table test for the predicate.
- `internal/adapters/caddy/websocket_upgrade_test.go` — always-run behavioural guard.
- `internal/adapters/caddy/websocket_upgrade_integration_test.go` — `//go:build integration`,
  real-Caddy end-to-end handshake.

Modified:

- `internal/adapters/caddy/timeout_handler.go`
- `internal/adapters/caddy/retry_handler.go`
- `internal/adapters/caddy/auth_handler.go`
- `test/architecture/response_writer_flush_test.go`
- `Makefile` (`integration` target)
- `docs/websockets.md`
- `CHANGELOG.md`

### Sequence

Happy path, kratos mode, default config:

1. Client sends `GET /ws` with `Connection: Upgrade`, `Upgrade: websocket`,
   `Sec-WebSocket-Key`, `Sec-WebSocket-Version: 13` and a valid
   `ory_kratos_session` cookie.
2. Header-strip handler deletes any client-sent `X-User-*`.
3. `AuthHandler` strips `X-User-*` again in Go, reads the cookie, calls Kratos
   `/sessions/whoami`, and on success sets `X-User-Id`, `X-User-Email`,
   `X-User-Verified`, `X-User-Role` **on the request**, then delegates.
4. `IdentityHeadersHandler` passes through (headers already set in step 3).
5. `BodySizeHandler` — no body, no limit applied; delegates with `w` untouched.
6. `RateLimitHandler` / `WAFEngineHandler` — counted and scanned as a normal
   request; neither wraps `w`.
7. `CircuitBreakerHandler` wraps `w` in `captureResponseWriter` (transparent:
   `Unwrap()` present) and delegates.
8. `RetryHandler`, **if enabled**, now sees `IsUpgradeRequest(r) == true` and
   delegates with the unwrapped `w`, exactly as it already does for
   non-idempotent methods. `retryResponseWriter` is never constructed.
9. `TimeoutHandler` now sees `IsUpgradeRequest(r) == true` and delegates with the
   request context unmodified — no `context.WithTimeout`, no
   `timeoutResponseWriter`.
10. Caddy `reverse_proxy` dials the app, forwards the upgrade, receives `101`,
    calls `rw.WriteHeader(101)`, then `http.NewResponseController(rw).Hijack()`,
    which walks the `Unwrap()` chain to the real connection.
11. Bytes are piped in both directions until either side closes. Go cleared the
    listener deadlines at hijack, so nothing in the sidecar bounds the lifetime.

Rejection path:

1-2. As above, but the cookie is absent or Kratos `whoami` returns non-200.
3. `AuthHandler` evaluates `IsUpgradeRequest(r)`; because it is true it writes
   `401` via `middleware.WriteErrorResponse(w, r, http.StatusUnauthorized,
   "unauthorized", "a valid session is required to open a WebSocket connection")`
   and returns `nil`. No redirect, no delegation, so `reverse_proxy` is never
   reached, the upstream handler is never invoked, and no hijack occurs.

### Error cases

| Case | Handling |
|---|---|
| No session cookie on an upgrade request | `401` JSON, chain stops at `AuthHandler` |
| Kratos `whoami` returns 401 / invalid session | `401` JSON, same path |
| Kratos unreachable on an upgrade request | `401` JSON, same path (matches the existing redirect-on-error branch; no fail-open) |
| Upgrade request to a `public_paths` entry | Unauthenticated upgrade proceeds, no `X-User-*` injected — unchanged |
| Role mismatch under `role_paths` | Existing `403` JSON; unchanged, already a plain status |
| Request carries `Upgrade` but upstream answers a normal `200` | Deliberately accepted trade-off: that request runs without `resilience.timeout` and without retry. Bounded by `server.write_timeout` / `server.read_timeout`. Recorded in Consequences. |
| Hijack unsupported (HTTP/2 or HTTP/3 upgrade) | Caddy's own `extended_connect_websocket_body` branch handles h2/h3; unchanged by this ADR |

No new error types, no new sentinel errors.

### Test strategy

**Unit — `internal/middleware/upgrade_test.go`.** Table test for
`IsUpgradeRequest`: `Connection: Upgrade`, `connection: upgrade`,
`Connection: keep-alive, Upgrade`, `Connection: Upgrade` with no `Upgrade` header,
`Upgrade: websocket` with no `Connection` header, `Upgrade: h2c`, neither header.
Nothing mocked.

**Behavioural, always-run — `internal/adapters/caddy/websocket_upgrade_test.go`.**
This is the test that must keep running in `make check`, so it must not require
Docker. It is the WebSocket sibling of `streaming_test.go`.

1. `TestCaddyHandlers_UpgradeSurvivesChain`: an `httptest.NewServer` whose handler
   composes the real handler structs — `CircuitBreakerHandler`, `RetryHandler`
   (enabled), `TimeoutHandler` (30 s), `BodySizeHandler`, `RateLimitHandler`,
   `WAFEngineHandler` — in the order `buildCatchAllHandlers` produces, around an
   innermost handler that reproduces Caddy 2.11.9's exact idiom:
   `rw.WriteHeader(101)` then `http.NewResponseController(rw).Hijack()`, then echoes
   bytes. The client is a raw `net.Dial` that writes the handshake by hand. Assert:
   status line is `HTTP/1.1 101 Switching Protocols`, and a payload written after
   the handshake comes back byte-identical. Mocked: nothing — real handler structs,
   real TCP, a stand-in only for Caddy's `reverse_proxy`.
2. `TestCaddyHandlers_UpgradeChainOrderMatchesProduction`: call
   `buildCatchAllHandlers` with a kratos-mode `ProxyConfig` and assert the
   `"handler"` names, in order, equal the order the test above composes. This is
   what stops test 1 from silently drifting into a synthetic stack (spec
   criterion 3). Failing this test means the composed chain must be updated, not
   the assertion.
3. `TestRetryHandler_DelegatesUpgradeUnbuffered`: assert the writer seen by `next`
   for an upgrade request is the one passed in, not a `*retryResponseWriter`, and
   that a non-upgrade `GET` still gets buffered.
4. `TestTimeoutHandler_DoesNotDeadlineUpgrade`: `TimeoutSeconds: 0.05`, upgrade
   request, `next` blocks 300 ms reading `r.Context().Done()`; assert the context
   was never cancelled and no `504` body was written. The negative case (non-upgrade
   request still times out) must be asserted in the same table so the fix cannot be
   over-applied.
5. `TestAuthHandler_UpgradeUnauthorizedReturns401`: mock Kratos via
   `httptest.NewServer` (precedent: `kratos_flow_integration_test.go`), cases =
   no cookie / cookie rejected by Kratos / Kratos unreachable. Assert `401`, assert
   `Location` is absent, and assert `next` was never invoked. A paired case with a
   valid session asserts `X-User-Id`, `X-User-Email`, `X-User-Verified` and
   `X-User-Role` are set on the request reaching `next`.

**Integration — `internal/adapters/caddy/websocket_upgrade_integration_test.go`
(`//go:build integration`).** Co-located with the adapter per ADR-087. Boots real
Caddy through `adapter.Start(ctx)` with a kratos-mode config (precedent:
`adapter_integration_test.go`), a mock Kratos `whoami` server and a mock upstream
that hand-rolls the `101` and echoes frames. Raw `net.Dial` client. This is the
literal reading of spec criteria 1-3: the genuine `reverse_proxy` module, the
genuine chain, a genuine handshake.

**Architectural invariant — `test/architecture/response_writer_flush_test.go`.**
Extend the AST walk to also match structs with a *named* field of type
`http.ResponseWriter`, not only embedders. Then split the result into two sets:

- *Transparent* wrappers must declare `Flush` and `Unwrap`.
- *Deliberately buffering* wrappers must declare **neither** `Unwrap` nor
  `Hijack`, and are listed in an explicit, commented allowlist
  (`caddy.retryResponseWriter`, `middleware.bufferingResponseWriter`) stating that
  the handler in front of each one bypasses request classes it cannot buffer.

Making the allowlist explicit is the point: the next person who adds a buffering
writer has to choose a side deliberately instead of defaulting into a silent hole.

**No new library.** The handshake is written and parsed by hand with
`net`/`bufio`/`net/http`. A WebSocket client library would add a dependency solely
to assert bytes we can assert directly, and would hide the handshake that is the
actual subject of the test.

### New dependencies

None.

## Consequences

- WebSocket connections survive longer than 30 seconds on a default configuration
  for the first time. This is a user-visible behaviour fix, not a regression.
- `resilience.retry.enabled: true` stops silently bricking upgrade routes. Retry
  still never applies to upgrades, which is correct — a handshake cannot be
  replayed — and that limitation is now documented rather than discovered.
- Kratos mode answers an unauthenticated upgrade with `401` instead of `302`. Any
  client that was relying on the `Location` header of that redirect breaks; none
  can realistically exist, because the WebSocket API never exposed it. Normal
  (non-upgrade) requests keep redirecting to the login UI, unchanged.
- A request that sends `Upgrade` headers but is answered normally escapes
  `resilience.timeout` and retry. Accepted as the price of a predicate evaluated
  before the upstream answers; the alternative (start a timer, cancel it on
  observing `101`) needs `context.WithCancelCause` and changes `ctx.Err()` from
  `DeadlineExceeded` to `Canceled` for every request in the system, which several
  call sites branch on. Not worth it for this edge.
- `test/architecture/response_writer_flush_test.go` now has an allowlist, which is
  a maintenance surface. Accepted: an explicit list of two is cheaper than the two
  defects an implicit exemption already cost.
- `make integration` currently runs only `./test/integration/`, so the
  integration-tagged tests already sitting in `internal/adapters/caddy/` have not
  been executing. The target is extended to cover that package too.
- `docs/websockets.md` gains a correct timeouts section. The "Summary" table rows
  for authentication and timeouts are corrected to match observed behaviour, as
  spec criterion 5 requires, rather than confirmed unchanged as the spec expected.
