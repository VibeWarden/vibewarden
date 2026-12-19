//go:build integration

package caddy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/middleware"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// This file is the end-to-end half of ADR-118 (#1521). The always-run
// behavioural test in websocket_upgrade_test.go composes the handler structs
// directly; this one boots real embedded Caddy and lets the genuine
// reverse_proxy module perform the upgrade, so it also covers the Caddy-side
// half of the contract (how handleUpgradeResponse reaches Hijack through the
// Unwrap chain, and that the request context is what bounds the tunnel).
//
// Co-located with the adapter per ADR-087 and run by `make integration`.

// newUpgradeEchoUpstream starts a stand-in app that completes a WebSocket
// handshake by hand and echoes every byte it receives. Request headers seen on
// the upgrade are published on seen.
func newUpgradeEchoUpstream(t *testing.T, seen chan<- http.Header) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !middleware.IsUpgradeRequest(r) {
			// Readiness polling and anything else the sidecar forwards.
			w.WriteHeader(http.StatusOK)
			return
		}

		select {
		case seen <- r.Header.Clone():
		default:
		}

		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)

		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("upstream could not hijack the upgraded connection: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(conn, brw)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// startKratosProxy boots the adapter with a kratos-mode config in which every
// resilience feature that wraps the ResponseWriter is switched on, and returns
// the sidecar's listen address.
func startKratosProxy(t *testing.T, kratosURL, upstreamAddr string, timeout time.Duration) string {
	t.Helper()

	SetRuntimeServices(RuntimeServices{
		Logger:                slog.Default(),
		RateLimiterFactory:    &fakeRateLimiterFactory{allowResult: ports.RateLimitResult{Allowed: true, Remaining: 99}},
		CircuitBreakerFactory: &fakeCBFactory{cb: &fakeCB{}},
	})

	listenAddr := fmt.Sprintf("127.0.0.1:%d", findFreePort(t))

	cfg := &ports.ProxyConfig{
		ListenAddr:   listenAddr,
		UpstreamAddr: upstreamAddr,
		Auth: ports.AuthConfig{
			Enabled:           true,
			KratosPublicURL:   kratosURL,
			SessionCookieName: testSessionCookie,
			LoginURL:          "/login",
		},
		ExtraHandlers: []ports.CaddyHandler{
			{Handler: map[string]any{
				"handler":      "vibewarden_authentication",
				"cookie_name":  testSessionCookie,
				"login_url":    "/login",
				"public_paths": []string{},
				"kratos_url":   kratosURL,
			}},
			{Handler: map[string]any{
				"handler":     "vibewarden_identity_headers",
				"cookie_name": testSessionCookie,
				"kratos_url":  kratosURL,
			}},
		},
		BodySize:  ports.BodySizeConfig{Enabled: true, MaxBytes: 1 << 20},
		RateLimit: ports.RateLimitConfig{Enabled: true, PerIP: ports.RateLimitRule{RequestsPerSecond: 100, Burst: 200}},
		Resilience: ports.ResilienceConfig{
			Timeout:        timeout,
			CircuitBreaker: ports.CircuitBreakerConfig{Enabled: true, Threshold: 5, Timeout: 30 * time.Second},
			Retry: ports.RetryConfig{
				Enabled:        true,
				MaxAttempts:    3,
				InitialBackoff: 100 * time.Millisecond,
				MaxBackoff:     time.Second,
				RetryOn:        []int{502, 503, 504},
			},
		},
	}

	adapter := NewAdapter(cfg, slog.Default(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	startErr := make(chan error, 1)
	go func() { startErr <- adapter.Start(ctx) }()

	t.Cleanup(func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		if err := adapter.Stop(stopCtx); err != nil {
			t.Errorf("Stop() error: %v", err)
		}
	})

	// The catch-all route needs a session, so poll the sidecar's own health
	// route instead — it is served before the auth chain.
	if err := waitForServer("http://"+listenAddr+"/_vibewarden/health", 10*time.Second); err != nil {
		t.Fatalf("proxy server did not start: %v", err)
	}
	return listenAddr
}

// TestAdapter_Integration_WebSocketUpgradeWithKratosSession is the literal
// reading of acceptance criteria 1-3 on #1521: a real handshake, through real
// Caddy, through the real kratos-mode chain, with a real tunnel behind it.
//
// resilience.timeout is deliberately set to 1s — far shorter than the life of
// the connection — because a WebSocket surviving past the timeout is exactly
// what regressed before ADR-118.
func TestAdapter_Integration_WebSocketUpgradeWithKratosSession(t *testing.T) {
	kratos := newMockKratos(t, "valid-session")
	seen := make(chan http.Header, 1)
	upstream := newUpgradeEchoUpstream(t, seen)

	listenAddr := startKratosProxy(t, kratos.URL, upstream.Listener.Addr().String(), time.Second)

	conn, err := net.DialTimeout("tcp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dialling sidecar: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatalf("setting connection deadline: %v", err)
	}

	writeHandshake(t, conn, listenAddr, "/ws", true)

	br := bufio.NewReader(conn)
	status, header := readHandshakeResponse(t, br)
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status = %d, want %d", status, http.StatusSwitchingProtocols)
	}
	if got := strings.ToLower(header.Get("Upgrade")); got != "websocket" {
		t.Errorf("Upgrade header = %q, want %q", got, "websocket")
	}

	select {
	case upstreamHeaders := <-seen:
		for _, tc := range []struct{ key, want string }{
			{"X-User-Id", testIdentityID},
			{"X-User-Email", testIdentityEmail},
			{"X-User-Verified", "true"},
			{"X-User-Role", "admin"},
		} {
			if got := upstreamHeaders.Get(tc.key); got != tc.want {
				t.Errorf("upstream saw %s = %q, want %q", tc.key, got, tc.want)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("upstream never received the upgrade request")
	}

	// Round-trip before and after the resilience.timeout deadline would have
	// fired. The second exchange is the regression assertion.
	for i, wait := range []time.Duration{0, 2 * time.Second} {
		time.Sleep(wait)

		payload := []byte(fmt.Sprintf("\x81\x08frame-%02d\x00\xff", i))
		if _, err := conn.Write(payload); err != nil {
			t.Fatalf("writing tunnelled payload %d: %v", i, err)
		}
		echoed := make([]byte, len(payload))
		if _, err := io.ReadFull(br, echoed); err != nil {
			t.Fatalf("reading echoed payload %d (the tunnel was torn down): %v", i, err)
		}
		if string(echoed) != string(payload) {
			t.Errorf("payload %d round-trip = %q, want %q", i, echoed, payload)
		}
	}
}

// TestAdapter_Integration_WebSocketUpgradeWithoutSessionIs401 covers acceptance
// criterion 2 end to end: no hijack, no partial upgrade, no redirect, and the
// upstream app never sees the request.
func TestAdapter_Integration_WebSocketUpgradeWithoutSessionIs401(t *testing.T) {
	kratos := newMockKratos(t, "valid-session")
	seen := make(chan http.Header, 1)
	upstream := newUpgradeEchoUpstream(t, seen)

	listenAddr := startKratosProxy(t, kratos.URL, upstream.Listener.Addr().String(), 30*time.Second)

	conn, err := net.DialTimeout("tcp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dialling sidecar: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatalf("setting connection deadline: %v", err)
	}

	writeHandshake(t, conn, listenAddr, "/ws", false)

	br := bufio.NewReader(conn)
	status, header := readHandshakeResponse(t, br)
	if status != http.StatusUnauthorized {
		t.Fatalf("handshake status = %d, want %d", status, http.StatusUnauthorized)
	}
	if loc := header.Get("Location"); loc != "" {
		t.Errorf("Location header = %q, want none: a WebSocket client cannot follow a redirect", loc)
	}

	select {
	case h := <-seen:
		t.Errorf("upstream was invoked for an unauthenticated upgrade (headers %v)", h)
	case <-time.After(500 * time.Millisecond):
	}
}
