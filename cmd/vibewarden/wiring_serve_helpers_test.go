package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	caddyadapter "github.com/vibewarden/vibewarden/internal/adapters/caddy"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/domain/authguard"
	"github.com/vibewarden/vibewarden/internal/plugins"
)

// TestBuildProxyConfig_MaxHeaderBytes verifies server.max_header_bytes reaches
// the proxy config unchanged (0 leaves the embedded proxy's 16 KiB default).
func TestBuildProxyConfig_MaxHeaderBytes(t *testing.T) {
	for _, want := range []int{0, 65536} {
		cfg := &config.Config{Server: config.ServerConfig{MaxHeaderBytes: want}}
		if got := buildProxyConfig(cfg, plugins.NewRegistry(slog.Default()), "test").MaxHeaderBytes; got != want {
			t.Errorf("MaxHeaderBytes = %d, want %d", got, want)
		}
	}
}

// buildTestRuntimeServices calls buildRuntimeServices with a discard logger and
// an empty plugin registry.
func buildTestRuntimeServices(t *testing.T, cfg *config.Config) caddyadapter.RuntimeServices {
	t.Helper()
	return buildTestRuntimeServicesWithRegistry(t, cfg, plugins.NewRegistry(slog.New(slog.NewJSONHandler(io.Discard, nil))))
}

// buildTestRuntimeServicesWithRegistry calls buildRuntimeServices with a discard
// logger and a caller-supplied plugin registry.
//
// os.Stdout is redirected for the duration of the call because
// buildRuntimeServices builds the audit logger over os.Stdout and captures it at
// construction time; without the redirect the wrong-token attempts below would
// print audit JSON into the test output.
func buildTestRuntimeServicesWithRegistry(t *testing.T, cfg *config.Config, registry *plugins.Registry) caddyadapter.RuntimeServices {
	t.Helper()

	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("opening %s: %v", os.DevNull, err)
	}
	t.Cleanup(func() { _ = devNull.Close() })

	realStdout := os.Stdout
	os.Stdout = devNull
	defer func() { os.Stdout = realStdout }()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return buildRuntimeServices(logger, nil, registry, nil, "test", cfg)
}

// TestBuildRuntimeServices_WiresAdminLockoutGuard pins the composition-root
// assignment itself. Without it, deleting the AdminLockoutGuard line from
// buildRuntimeServices leaves every other test green while the lockout is a
// production no-op: the adapter and middleware tests all inject their own guard.
func TestBuildRuntimeServices_WiresAdminLockoutGuard(t *testing.T) {
	svc := buildTestRuntimeServices(t, nil)

	if svc.AdminLockoutGuard == nil {
		t.Fatal("RuntimeServices.AdminLockoutGuard is nil; admin-token lockout would be disabled in production")
	}
}

// TestBuildRuntimeServices_AdminLockoutGuardThrottlesAdminAuthHandler drives the
// wired guard end to end: an AdminAuthHandler provisioned from the RuntimeServices
// that buildRuntimeServices actually returns must throttle after
// authguard.DefaultThreshold wrong-token attempts from one client IP.
//
// This covers the composition root with the real adapter and the real default
// policy, rather than a fake guard configured by the test.
func TestBuildRuntimeServices_AdminLockoutGuardThrottlesAdminAuthHandler(t *testing.T) {
	svc := buildTestRuntimeServices(t, nil)

	h := &caddyadapter.AdminAuthHandler{
		Config: caddyadapter.AdminAuthHandlerConfig{Enabled: true, Token: "correct-token"},
	}
	if err := h.ProvisionWith(svc); err != nil {
		t.Fatalf("ProvisionWith() error = %v", err)
	}

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})

	probe := func(token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/_vibewarden/admin/users", nil)
		req.RemoteAddr = "198.51.100.7:5555"
		req.Header.Set("X-Admin-Key", token)
		w := httptest.NewRecorder()
		if err := h.ServeHTTP(w, req, next); err != nil {
			t.Fatalf("ServeHTTP() error = %v", err)
		}
		return w
	}

	// Attempts 1..DefaultThreshold are plain 401s; the last one arms the lockout.
	for i := 1; i <= authguard.DefaultThreshold; i++ {
		if got := probe("wrong").Code; got != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want %d", i, got, http.StatusUnauthorized)
		}
	}

	// The next request is rejected during the cooldown. The correct token is
	// supplied on purpose: a locked-out client must be turned away before the
	// token is compared.
	w := probe("correct-token")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("post-threshold status = %d, want %d", w.Code, http.StatusTooManyRequests)
	}
	if got := w.Header().Get("Retry-After"); got == "" {
		t.Error("Retry-After header is missing on the lockout response")
	}
	if got := w.Header().Get("WWW-Authenticate"); got != "" {
		t.Errorf("WWW-Authenticate = %q on a lockout response, want none", got)
	}

	// A different client IP is unaffected by the first client's lockout.
	req := httptest.NewRequest(http.MethodGet, "/_vibewarden/admin/users", nil)
	req.RemoteAddr = "198.51.100.8:5555"
	req.Header.Set("X-Admin-Key", "correct-token")
	other := httptest.NewRecorder()
	if err := h.ServeHTTP(other, req, next); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}
	if other.Code != http.StatusOK {
		t.Errorf("second client status = %d, want %d", other.Code, http.StatusOK)
	}
}
