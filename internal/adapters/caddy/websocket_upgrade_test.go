package caddy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	gocaddy "github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/vibewarden/vibewarden/internal/ports"
)

// This file is the behavioural guard for ADR-118 (#1521): a WebSocket upgrade
// must survive VibeWarden's own handler chain. It is the upgrade sibling of
// streaming_test.go and deliberately requires no Docker, so it runs in
// `make check` on every commit.
//
// The handshake is written and parsed by hand over a raw net.Dial. A WebSocket
// client library would add a dependency purely to assert bytes that can be
// asserted directly, and would hide the handshake that is the subject of the
// test. Sec-WebSocket-Accept is not computed: nothing here parses it, and the
// SHA-1 it requires is on the gosec import blocklist.

const (
	testSessionCookie = "ory_kratos_session"
	testIdentityID    = "8d9f1b30-0d6f-4b38-9c3f-7e3b2b4a1c55"
	testIdentityEmail = "vibe@example.test"
)

// upstreamOwnedHandlers are the entries in the production catch-all chain that
// belong to Caddy, not to VibeWarden. They cannot be composed from Go structs
// in a unit test, and their upgrade transparency is upstream's contract:
// "headers" never touches the ResponseWriter, "encode" declares Unwrap(), and
// "reverse_proxy" is the handler that performs the hijack and is replaced here
// by a stand-in reproducing its exact idiom.
var upstreamOwnedHandlers = []string{"headers", "encode", "reverse_proxy"}

// namedMiddleware pairs a Caddy handler name as it appears in the generated
// JSON with a closure that wraps the next handler in the live Go struct
// implementing it.
//
// wrap closes over a concrete handler type rather than storing a
// caddyhttp.MiddlewareHandler. Dispatching through that interface makes gosec's
// taint analysis treat every MiddlewareHandler in the package as reachable from
// an untrusted request, which lights up unrelated handlers (me_handler) with
// false SSRF findings.
type namedMiddleware struct {
	name string
	wrap func(next caddyhttp.Handler) caddyhttp.Handler
}

// productionKratosProxyConfig returns the ProxyConfig the serve path builds for
// a kratos-mode install with every resilience feature switched on. The
// ExtraHandlers mirror what internal/plugins/auth and the WAF plugin
// contribute, in contribution order.
func productionKratosProxyConfig() *ports.ProxyConfig {
	return &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
		Auth: ports.AuthConfig{
			Enabled:           true,
			KratosPublicURL:   "http://127.0.0.1:4433",
			SessionCookieName: testSessionCookie,
			LoginURL:          "/login",
		},
		AdminAuth: ports.AdminAuthConfig{Enabled: true, Token: "admin-token"},
		ExtraHandlers: []ports.CaddyHandler{
			{Handler: map[string]any{"handler": "vibewarden_authentication"}, Priority: 10},
			{Handler: map[string]any{"handler": "vibewarden_identity_headers"}, Priority: 20},
			{Handler: map[string]any{"handler": "vibewarden_waf_engine"}, Priority: 30},
		},
		BodySize:  ports.BodySizeConfig{Enabled: true, MaxBytes: 1 << 20},
		RateLimit: ports.RateLimitConfig{Enabled: true, PerIP: ports.RateLimitRule{RequestsPerSecond: 100, Burst: 200}},
		Resilience: ports.ResilienceConfig{
			Timeout:        30 * time.Second,
			CircuitBreaker: ports.CircuitBreakerConfig{Enabled: true, Threshold: 5, Timeout: 30 * time.Second},
			Retry: ports.RetryConfig{
				Enabled:        true,
				MaxAttempts:    3,
				InitialBackoff: 100 * time.Millisecond,
				MaxBackoff:     10 * time.Second,
				RetryOn:        []int{502, 503, 504},
			},
		},
		Compression: ports.CompressionConfig{Enabled: true, Algorithms: []string{"gzip"}},
	}
}

// kratosUpgradeChain composes the live VibeWarden handler structs in the order
// buildCatchAllHandlers emits them for productionKratosProxyConfig.
// TestCaddyHandlers_UpgradeChainOrderMatchesProduction keeps the two in step.
func kratosUpgradeChain(t *testing.T, kratosURL string) []namedMiddleware {
	t.Helper()

	adminAuth := &AdminAuthHandler{Config: AdminAuthHandlerConfig{Enabled: true, Token: "admin-token"}}
	if err := adminAuth.ProvisionWith(RuntimeServices{}); err != nil {
		t.Fatalf("provisioning admin auth handler: %v", err)
	}

	auth := &AuthHandler{Config: AuthHandlerConfig{
		CookieName: testSessionCookie,
		LoginURL:   "/login",
		KratosURL:  kratosURL,
	}}
	if err := auth.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("provisioning auth handler: %v", err)
	}

	waf := &WAFEngineHandler{Config: WAFEngineHandlerConfig{
		Mode: "block",
		Rules: WAFEngineHandlerRulesConfig{
			SQLInjection: true, XSS: true, PathTraversal: true, CmdInjection: true,
		},
	}}
	if err := waf.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("provisioning WAF engine handler: %v", err)
	}

	rateLimit := &RateLimitHandler{Config: RateLimitHandlerConfig{
		Enabled: true,
		PerIP:   RateLimitRuleHandlerConfig{RequestsPerSecond: 100, Burst: 200},
		PerUser: RateLimitRuleHandlerConfig{RequestsPerSecond: 100, Burst: 200},
	}}
	if err := rateLimit.ProvisionWith(RuntimeServices{
		RateLimiterFactory: &fakeRateLimiterFactory{allowResult: ports.RateLimitResult{Allowed: true, Remaining: 199}},
	}); err != nil {
		t.Fatalf("provisioning rate limit handler: %v", err)
	}
	t.Cleanup(func() { _ = rateLimit.Cleanup() })

	retry := &RetryHandler{Config: RetryHandlerConfig{
		MaxAttempts:      3,
		InitialBackoffMs: 100,
		MaxBackoffMs:     10000,
		RetryOn:          []int{502, 503, 504},
	}}
	if err := retry.ProvisionWith(RuntimeServices{}); err != nil {
		t.Fatalf("provisioning retry handler: %v", err)
	}

	timeout := &TimeoutHandler{Config: TimeoutHandlerConfig{TimeoutSeconds: 30}}
	if err := timeout.ProvisionWith(RuntimeServices{}); err != nil {
		t.Fatalf("provisioning timeout handler: %v", err)
	}

	identityHeaders := &IdentityHeadersHandler{}
	bodySize := &BodySizeHandler{Config: BodySizeHandlerConfig{MaxBytes: 1 << 20}}
	circuitBreaker := &CircuitBreakerHandler{cb: &fakeCB{}}

	return []namedMiddleware{
		{"vibewarden_admin_auth", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return adminAuth.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_authentication", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return auth.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_identity_headers", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return identityHeaders.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_waf_engine", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return waf.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_body_size", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return bodySize.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_rate_limit", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return rateLimit.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_circuit_breaker", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return circuitBreaker.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_retry", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return retry.ServeHTTP(w, r, next)
			})
		}},
		{"vibewarden_timeout", func(next caddyhttp.Handler) caddyhttp.Handler {
			return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				return timeout.ServeHTTP(w, r, next)
			})
		}},
	}
}

// chainMiddleware folds mws around final so that mws[0] runs outermost, the way
// Caddy composes a route's handler list.
func chainMiddleware(mws []namedMiddleware, final caddyhttp.Handler) caddyhttp.Handler {
	h := final
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i].wrap(h)
	}
	return h
}

// newMockKratos starts a stand-in for the Kratos public API. whoami answers 200
// with an active session for the configured cookie value and 401 for anything
// else.
func newMockKratos(t *testing.T, validCookie string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/whoami" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.Contains(r.Header.Get("Cookie"), validCookie) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"active": true,
			"identity": map[string]any{
				"id":     testIdentityID,
				"traits": map[string]any{"email": testIdentityEmail, "role": "admin"},
				"verifiable_addresses": []map[string]any{
					{"value": testIdentityEmail, "via": "email", "verified": true},
				},
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// upgradeTunnelHandler reproduces, byte for byte, what Caddy 2.11.9's
// reverse_proxy does for an upgrade response in
// modules/caddyhttp/reverseproxy/streaming.go handleUpgradeResponse: write the
// 101, then hijack through http.ResponseController. It then echoes every byte
// the client sends, so the test can prove the tunnel is really connected.
//
// The request headers seen at this point are published on seen: this is the
// request the upstream app would receive.
func upgradeTunnelHandler(seen chan<- http.Header, tunnelErr chan<- error) caddyhttp.Handler {
	return caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		seen <- r.Header.Clone()

		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)

		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			tunnelErr <- fmt.Errorf("hijacking upgraded connection: %w", err)
			return nil
		}
		defer func() { _ = conn.Close() }()

		if _, err := io.Copy(conn, brw); err != nil && !errors.Is(err, io.EOF) {
			tunnelErr <- fmt.Errorf("echoing tunnelled bytes: %w", err)
			return nil
		}
		tunnelErr <- nil
		return nil
	})
}

// writeHandshake sends a hand-written WebSocket handshake over conn.
func writeHandshake(t *testing.T, conn net.Conn, host, path string, withCookie bool) {
	t.Helper()

	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&req, "Host: %s\r\n", host)
	req.WriteString("Connection: keep-alive, Upgrade\r\n")
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	// A client-supplied identity header must never reach the upstream.
	req.WriteString("X-User-Id: spoofed-by-client\r\n")
	if withCookie {
		fmt.Fprintf(&req, "Cookie: %s=valid-session\r\n", testSessionCookie)
	}
	req.WriteString("\r\n")

	if _, err := io.WriteString(conn, req.String()); err != nil {
		t.Fatalf("writing handshake: %v", err)
	}
}

// readHandshakeResponse reads the status line and headers of the handshake
// response, leaving the reader positioned at the first tunnelled byte.
func readHandshakeResponse(t *testing.T, br *bufio.Reader) (int, http.Header) {
	t.Helper()

	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("reading handshake response: %v", err)
	}
	// A 101 has no body; Go leaves the reader at the tunnelled bytes.
	if resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	return resp.StatusCode, resp.Header
}

// TestCaddyHandlers_UpgradeSurvivesChain performs a real handshake through the
// real handler structs, in production order, and proves that the resulting
// tunnel carries bytes in both directions unmodified.
func TestCaddyHandlers_UpgradeSurvivesChain(t *testing.T) {
	kratos := newMockKratos(t, "valid-session")

	seen := make(chan http.Header, 1)
	tunnelErr := make(chan error, 1)
	chain := chainMiddleware(kratosUpgradeChain(t, kratos.URL), upgradeTunnelHandler(seen, tunnelErr))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := chain.ServeHTTP(w, r); err != nil {
			t.Errorf("chain.ServeHTTP: %v", err)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		t.Fatalf("dialling test server: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatalf("setting connection deadline: %v", err)
	}

	writeHandshake(t, conn, host, "/ws", true)

	br := bufio.NewReader(conn)
	status, header := readHandshakeResponse(t, br)
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status = %d, want %d", status, http.StatusSwitchingProtocols)
	}
	if got := strings.ToLower(header.Get("Upgrade")); got != "websocket" {
		t.Errorf("Upgrade header = %q, want %q", got, "websocket")
	}

	// The upstream must see the injected identity, not the client's spoof.
	upstreamHeaders := <-seen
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

	// Bytes must cross the tunnel unmodified in both directions.
	payload := []byte("\x81\x05hello binary\x00\xff frame bytes")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("writing tunnelled payload: %v", err)
	}
	echoed := make([]byte, len(payload))
	if _, err := io.ReadFull(br, echoed); err != nil {
		t.Fatalf("reading echoed payload: %v", err)
	}
	if string(echoed) != string(payload) {
		t.Errorf("tunnelled payload round-trip = %q, want %q", echoed, payload)
	}

	_ = conn.Close()
	select {
	case err := <-tunnelErr:
		if err != nil {
			t.Errorf("tunnel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("tunnel handler did not finish within 5s")
	}
}

// TestCaddyHandlers_UpgradeChainOrderMatchesProduction stops the chain composed
// by kratosUpgradeChain from drifting into a synthetic stack. It is what
// satisfies acceptance criterion 3 on #1521: the behavioural test must exercise
// the handlers production actually installs, in production order.
//
// A new handler added to buildCatchAllHandlers fails this test until it is
// either composed into kratosUpgradeChain or declared upstream-owned, which
// forces a deliberate decision about its upgrade transparency.
func TestCaddyHandlers_UpgradeChainOrderMatchesProduction(t *testing.T) {
	handlers, err := buildCatchAllHandlers(productionKratosProxyConfig())
	if err != nil {
		t.Fatalf("buildCatchAllHandlers() unexpected error: %v", err)
	}

	var production []string
	for _, h := range handlers {
		name, ok := h["handler"].(string)
		if !ok {
			t.Fatalf("handler entry %v has no string \"handler\" key", h)
		}
		production = append(production, name)
	}

	var want []string
	for _, nm := range kratosUpgradeChain(t, "http://127.0.0.1:4433") {
		want = append(want, nm.name)
	}

	var got []string
	for _, name := range production {
		if slices.Contains(upstreamOwnedHandlers, name) {
			continue
		}
		got = append(got, name)
	}

	if !slices.Equal(got, want) {
		t.Errorf("VibeWarden handlers in the production catch-all chain =\n  %v\nbut the behavioural test composes\n  %v\n"+
			"update kratosUpgradeChain (and TestCaddyHandlers_UpgradeSurvivesChain) to match production, not the other way round",
			got, want)
	}
}

// recordingWriterHandler captures the ResponseWriter and request it is called
// with so a test can assert what the handler above it passed down.
type recordingWriterHandler struct {
	gotWriter  http.ResponseWriter
	gotRequest *http.Request
	block      time.Duration
	status     int
}

func (h *recordingWriterHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) error {
	h.gotWriter = w
	h.gotRequest = r
	if h.block > 0 {
		select {
		case <-r.Context().Done():
		case <-time.After(h.block):
		}
	}
	if h.status != 0 {
		w.WriteHeader(h.status)
	}
	return nil
}

// TestRetryHandler_DelegatesUpgradeUnbuffered asserts the retry handler hands an
// upgrade request the writer it was given, and keeps buffering everything else.
// retryResponseWriter implements neither Hijacker nor Unwrap, so buffering an
// upgrade commits a 101 with no tunnel behind it and the client hangs forever.
func TestRetryHandler_DelegatesUpgradeUnbuffered(t *testing.T) {
	tests := []struct {
		name         string
		headers      map[string]string
		wantBuffered bool
	}{
		{
			name:         "websocket upgrade is delegated unbuffered",
			headers:      map[string]string{"Connection": "keep-alive, Upgrade", "Upgrade": "websocket"},
			wantBuffered: false,
		},
		{
			name:         "plain GET is still buffered",
			headers:      nil,
			wantBuffered: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &RetryHandler{Config: RetryHandlerConfig{MaxAttempts: 3, RetryOn: []int{502}}}
			if err := h.ProvisionWith(RuntimeServices{}); err != nil {
				t.Fatalf("ProvisionWith() error: %v", err)
			}

			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			next := &recordingWriterHandler{status: http.StatusOK}

			if err := h.ServeHTTP(rec, r, next); err != nil {
				t.Fatalf("ServeHTTP() error: %v", err)
			}

			_, buffered := next.gotWriter.(*retryResponseWriter)
			if buffered != tt.wantBuffered {
				t.Errorf("next saw %T (buffered = %v), want buffered = %v",
					next.gotWriter, buffered, tt.wantBuffered)
			}
			if !tt.wantBuffered && next.gotWriter != http.ResponseWriter(rec) {
				t.Errorf("next saw %T, want the writer passed to ServeHTTP", next.gotWriter)
			}
		})
	}
}

// TestRetryHandlerWriter_StaysOpaque pins the decision that retryResponseWriter
// must not grow Unwrap or Hijack. Adding either would let a hijack reach the
// real connection while the buffered status line is still in memory.
func TestRetryHandlerWriter_StaysOpaque(t *testing.T) {
	var rw any = newRetryResponseWriter(httptest.NewRecorder())

	if _, ok := rw.(http.Hijacker); ok {
		t.Error("retryResponseWriter implements http.Hijacker; it buffers the response, so a hijack past it " +
			"would write to a connection with no committed status line (ADR-118)")
	}
	if _, ok := rw.(interface{ Unwrap() http.ResponseWriter }); ok {
		t.Error("retryResponseWriter implements Unwrap(); http.ResponseController would then hijack past the buffer (ADR-118)")
	}
}

// TestTimeoutHandler_DoesNotDeadlineUpgrade is the regression test for the
// 30-second WebSocket teardown that shipped in every default install: the
// timeout handler derived a context deadline that Caddy's upgrade goroutine
// watches, so it closed the upstream connection while the tunnel was healthy.
//
// The negative case is asserted in the same table on purpose. Without it the
// fix could silently disable resilience.timeout for every request.
func TestTimeoutHandler_DoesNotDeadlineUpgrade(t *testing.T) {
	tests := []struct {
		name         string
		headers      map[string]string
		wantTimedOut bool
	}{
		{
			name:         "upgrade request is never deadlined",
			headers:      map[string]string{"Connection": "Upgrade", "Upgrade": "websocket"},
			wantTimedOut: false,
		},
		{
			name:         "plain request still times out",
			headers:      nil,
			wantTimedOut: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &TimeoutHandler{Config: TimeoutHandlerConfig{TimeoutSeconds: 0.05}}
			if err := h.ProvisionWith(RuntimeServices{}); err != nil {
				t.Fatalf("ProvisionWith() error: %v", err)
			}

			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			next := &recordingWriterHandler{block: 300 * time.Millisecond}

			if err := h.ServeHTTP(rec, r, next); err != nil {
				t.Fatalf("ServeHTTP() error: %v", err)
			}

			ctxErr := next.gotRequest.Context().Err()
			timedOut := errors.Is(ctxErr, context.DeadlineExceeded)
			if timedOut != tt.wantTimedOut {
				t.Errorf("request context error = %v (deadline exceeded = %v), want deadline exceeded = %v",
					ctxErr, timedOut, tt.wantTimedOut)
			}

			gotStatus := rec.Code
			wantStatus := http.StatusOK
			if tt.wantTimedOut {
				wantStatus = http.StatusGatewayTimeout
			}
			if gotStatus != wantStatus {
				t.Errorf("status = %d, want %d (body %q)", gotStatus, wantStatus, rec.Body.String())
			}

			if !tt.wantTimedOut {
				if _, wrapped := next.gotWriter.(*timeoutResponseWriter); wrapped {
					t.Error("next saw a *timeoutResponseWriter for an upgrade request, want the unwrapped writer")
				}
				if _, hasDeadline := next.gotRequest.Context().Deadline(); hasDeadline {
					t.Error("upgrade request context carries a deadline, want none")
				}
			}
		})
	}
}

// TestAuthHandler_UpgradeUnauthorizedReturns401 covers acceptance criterion 2 on
// #1521: an upgrade with no usable session is answered with a plain 401 before
// any hijack, and the upstream handler is never reached. Normal requests keep
// redirecting to the login UI.
func TestAuthHandler_UpgradeUnauthorizedReturns401(t *testing.T) {
	kratos := newMockKratos(t, "valid-session")

	tests := []struct {
		name       string
		kratosURL  string
		cookie     string
		upgrade    bool
		wantStatus int
		wantNext   bool
	}{
		{
			name:       "upgrade with no cookie",
			kratosURL:  kratos.URL,
			upgrade:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "upgrade with a cookie kratos rejects",
			kratosURL:  kratos.URL,
			cookie:     "expired-session",
			upgrade:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "upgrade with kratos unreachable",
			kratosURL:  "http://127.0.0.1:1",
			cookie:     "valid-session",
			upgrade:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "upgrade with a valid session",
			kratosURL:  kratos.URL,
			cookie:     "valid-session",
			upgrade:    true,
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name:       "normal request with no cookie still redirects",
			kratosURL:  kratos.URL,
			wantStatus: http.StatusFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &AuthHandler{Config: AuthHandlerConfig{
				CookieName: testSessionCookie,
				LoginURL:   "/login",
				KratosURL:  tt.kratosURL,
			}}
			if err := h.Provision(gocaddy.Context{}); err != nil {
				t.Fatalf("Provision() error: %v", err)
			}

			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			if tt.upgrade {
				r.Header.Set("Connection", "keep-alive, Upgrade")
				r.Header.Set("Upgrade", "websocket")
			}
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: testSessionCookie, Value: tt.cookie})
			}

			rec := httptest.NewRecorder()
			next := &recordingWriterHandler{status: http.StatusOK}

			if err := h.ServeHTTP(rec, r, next); err != nil {
				t.Fatalf("ServeHTTP() error: %v", err)
			}

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if gotNext := next.gotRequest != nil; gotNext != tt.wantNext {
				t.Errorf("next invoked = %v, want %v", gotNext, tt.wantNext)
			}
			if tt.wantStatus == http.StatusUnauthorized {
				if loc := rec.Header().Get("Location"); loc != "" {
					t.Errorf("Location header = %q, want none: a WebSocket client cannot follow a redirect", loc)
				}
			}
			if tt.wantNext {
				for key, want := range map[string]string{
					"X-User-Id":       testIdentityID,
					"X-User-Email":    testIdentityEmail,
					"X-User-Verified": "true",
					"X-User-Role":     "admin",
				} {
					if got := next.gotRequest.Header.Get(key); got != want {
						t.Errorf("next saw %s = %q, want %q", key, got, want)
					}
				}
			}
		})
	}
}
