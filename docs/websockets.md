# WebSocket and Streaming Pass-Through

VibeWarden proxies WebSocket connections and streaming HTTP responses
(Server-Sent Events, chunked LLM token streams) transparently. No configuration
is required — it just works.

---

## How it works

Caddy, the embedded reverse proxy, handles the HTTP `Upgrade` mechanism
automatically. When a client sends an HTTP request with:

```
Connection: Upgrade
Upgrade: websocket
```

Caddy forwards the upgrade handshake to the upstream application and then
bridges the resulting TCP connection bi-directionally. VibeWarden does not
inspect or buffer individual WebSocket frames.

---

## Security checks on the upgrade request

All security checks run on the **initial HTTP upgrade request** — the standard
HTTP `GET` that initiates the handshake. Once the connection is established,
the raw TCP stream is forwarded unchanged.

### Authentication

Auth is enforced on the upgrade request using the same mechanism as any other
request:

- **Kratos mode:** the `ory_kratos_session` cookie must be present and valid.
- **JWT mode:** `Authorization: Bearer <token>` must be present and pass JWKS
  validation.
- **API key mode:** the configured key header (default: `X-API-Key`) must
  contain a valid key.

If the upgrade request fails auth, VibeWarden returns `401 Unauthorized` and
the WebSocket connection is never opened. The upstream application never sees
the request.

The `401` is specific to upgrade requests. In Kratos mode a *normal*
unauthenticated request is redirected to `auth.login_url` (`302`) so a browser
navigation lands on the login page, but the browser `WebSocket` constructor
never follows a redirect: it fails the connection with an opaque error that
carries no status, which the app cannot tell apart from the server being down.
So an unauthenticated upgrade gets the plain `401` instead, with no `Location`
header (#1521).

On a successful check the upgrade request carries the same identity headers to
your app as any other request: `X-User-Id`, `X-User-Email`, `X-User-Verified`
and `X-User-Role`. Any `X-User-*` header the client sent itself is stripped
first.

### Rate limiting

Rate limiting applies to the upgrade request, not to individual WebSocket
frames. Each new WebSocket connection consumes one token from the per-IP
and per-user buckets. Messages sent over an already-established connection
are not counted.

This means a client that sends many messages over a single WebSocket
connection will not be rate limited on those messages. Rate limiting
remains effective at preventing a flood of new connection attempts.

---

## Timeouts

Nothing in VibeWarden bounds the lifetime of an established WebSocket
connection. Caddy keeps it alive until either side closes it or a network error
occurs; your application controls the lifetime.

That holds because VibeWarden explicitly excludes upgrade requests from the
settings that would otherwise cut the connection:

- `resilience.timeout` (default `30s`) is **not** applied to an upgrade request.
  It bounds how long the upstream may take to *respond*, and an upgrade's
  response arrives immediately — but the handler stays blocked in the tunnel for
  the whole life of the connection, and Caddy closes the upstream connection as
  soon as the request context is done.
- `resilience.retry` is **not** applied either. A handshake cannot be replayed,
  and the retry middleware buffers the whole response, which an upgrade never
  produces.
- `server.read_timeout` / `server.write_timeout` apply only to the upgrade
  handshake itself (the initial HTTP round-trip). Go clears the listener
  deadlines when the connection is hijacked, so they do not reach the tunnel.

!!! warning "Behaviour fixed in #1521"

    Earlier releases applied `resilience.timeout` to upgrade requests too, so on
    a default install **every WebSocket connection was torn down after 30
    seconds** and the app saw an unexplained disconnect. If you worked around
    that by setting `resilience.timeout: "0"`, you can put it back: the default
    is correct again, and leaving it off costs you the 504 on a genuinely hung
    upstream. See
    [ADR-118](https://github.com/vibewarden/vibewarden/blob/main/decisions/adr-118-websocket-upgrade-transparency.md).

If your app needs idle timeouts on WebSocket connections, implement them in the
application layer (e.g. send periodic pings and close on missed pongs).

---

## Example config

No special configuration is needed. A standard reverse-proxy setup works:

```yaml
upstream:
  url: "http://localhost:3000"

rate_limit:
  enabled: true

admin:
  enabled: true
  token: ${VIBEWARDEN_ADMIN_TOKEN}

kratos:
  admin_url: http://127.0.0.1:4434

database:
  url: postgres://<user>:<pass>@localhost:5432/vibewarden?sslmode=disable
```

With the config above, WebSocket connections to VibeWarden are automatically
proxied to `http://localhost:3000`. The upgrade handshake is authenticated and
rate-limited; individual frames are not.

---

## Server-Sent Events and streaming responses

Streaming HTTP responses are forwarded as they are produced. When your app
writes a chunk and flushes, the bytes leave VibeWarden immediately; nothing
waits for the response to complete. This covers `text/event-stream`, chunked
LLM token streams, and any other incremental response.

Internally every VibeWarden response wrapper (metrics, tracing, access log,
circuit breaker, timeout) forwards `Flush()` and exposes the writer underneath
through `Unwrap()`, so a flush survives the whole chain. Before this was fixed
(#1526) the wrappers hid `http.Flusher` and clients received nothing until the
connection closed.

The same `Unwrap()` chain is what lets a WebSocket upgrade hijack the raw
connection: the proxy reaches both the flusher and the hijacker through
`http.ResponseController`. A wrapper that buffers the response by design cannot
expose either, so the handler in front of it skips the request classes it cannot
serve — which is why `resilience.retry` is not applied to an upgrade (#1521).

What your app must do:

- Set `Content-Type: text/event-stream` (SSE) and do not set `Content-Length`.
- Flush after each event. Most frameworks buffer until you ask them not to.

### Settings that still buffer or cut a stream

These apply to streaming **HTTP responses** (SSE, chunked output), not to
WebSocket connections: an upgrade request is excluded from `resilience.timeout`
and `resilience.retry`, and the listener deadlines are cleared when the
connection is hijacked. See [Timeouts](#timeouts) above.

| Setting | Effect on a streaming response |
|---|---|
| `resilience.timeout` (default `30s`) | Counts the **whole response** as one request. A stream held open longer than the timeout is cut when the deadline fires. Raise it, or set `"0"` to disable, if you serve long-lived SSE. |
| `server.write_timeout` (default `60s`) | The listener's own ceiling on one response, so it cuts a stream after 60 s even with `resilience.timeout` disabled. Raise it, or set `"0"`, together with the setting above. |
| `server.write_idle_timeout` (default `1m`) | Fires only when a write to the client makes **no progress**, for example because the client stopped reading. A quiet stream is safe: the deadline covers a write in flight, not the pause between events. Leave it on. |
| `resilience.retry.enabled` (default `false`) | Buffers the entire response in memory so a failed attempt can be discarded. A stream never "completes", so the client sees nothing and memory grows. Leave retry off when streaming. |
| egress `response_validation.enabled` (default `false`) | Buffers the upstream body to validate it against the JSON Schema. Applies to any egress route you enable it on, in both addressing modes: transparent (`HTTP_PROXY` + `X-Egress-URL`) and named (`/_egress/{route}`). See [Egress](egress.md). |

Auth and rate limiting otherwise behave exactly as for a normal request: they
are evaluated once, before the first byte is written.

---

## Structured log events

The upgrade request is logged like any other HTTP request
(`event_type: request.proxied`). There is no separate event type for
WebSocket frame activity because frames are not inspected.

A failed upgrade due to auth is logged as `event_type: auth.denied`.
A failed upgrade due to rate limiting is logged as
`event_type: rate_limit.blocked`.

---

## Summary

| Concern | Behaviour |
|---|---|
| Upgrade handshake | Caddy handles `Connection: Upgrade` automatically |
| Authentication | Checked on the upgrade request; deny = plain `401` with no `Location`, connection never opened. `X-User-Id` / `X-User-Email` / `X-User-Verified` / `X-User-Role` are injected on success |
| Rate limiting | One token consumed per new connection, not per frame |
| Timeouts | `resilience.timeout` and `resilience.retry` are not applied to an upgrade request at all; the listener deadlines are cleared on hijack, so nothing in the sidecar bounds an established connection |
| Frame inspection | Not performed; Caddy bridges the raw TCP stream |
| SSE / chunked streaming | Flushed through unbuffered; `resilience.retry` and egress `response_validation` buffer by design |
| Config changes needed | None for WebSockets. For long-lived **SSE** streams, raise or disable `resilience.timeout` and `server.write_timeout` |
