package middleware

import (
	"net/http"
	"strings"
)

// IsUpgradeRequest reports whether r is an HTTP protocol-upgrade handshake —
// the GET that opens a WebSocket connection, or any other RFC 9110 §7.8
// upgrade such as h2c.
//
// A request qualifies when its Connection header carries the "upgrade" token
// (the header is a comma-separated token list and the comparison is
// case-insensitive) and its Upgrade header is non-empty. This is the same test
// Caddy's reverse proxy applies in upgradeType before it hands the connection
// over to handleUpgradeResponse, so a handler that trusts this predicate and a
// handler that does not agree on exactly the same set of requests.
//
// # Upgrade transparency
//
// Every handler between the client and reverse_proxy must be transparent to an
// upgrade: once the upstream answers 101, Caddy calls
// http.NewResponseController(w).Hijack() and takes ownership of the raw
// connection, after which nothing in the chain can observe, bound or rewrite
// the bytes that follow. Two consequences follow, and both are enforced by
// test/architecture/response_writer_flush_test.go:
//
//   - A ResponseWriter wrapper must declare Unwrap() http.ResponseWriter so the
//     ResponseController can walk past it to the writer that can hijack.
//   - A wrapper that buffers by design cannot be made transparent — hijacking
//     past it would write frames to a connection whose buffered status line was
//     never sent. The handler in front of such a writer must instead decline
//     the request class, which is what IsUpgradeRequest is for.
//
// See ADR-118. Callers must evaluate this before contacting the upstream, so a
// request that advertises Upgrade but is answered normally is treated as an
// upgrade too; that trade-off is recorded in the ADR.
func IsUpgradeRequest(r *http.Request) bool {
	if r == nil || r.Header == nil {
		return false
	}
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	return headerListContainsToken(r.Header.Values("Connection"), "upgrade")
}

// headerListContainsToken reports whether any of the comma-separated header
// values contains token, compared case-insensitively after trimming optional
// whitespace. It implements the token-list matching RFC 9110 §5.6.1 requires
// for Connection and other list-typed headers.
func headerListContainsToken(values []string, token string) bool {
	for _, value := range values {
		for _, field := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), token) {
				return true
			}
		}
	}
	return false
}
