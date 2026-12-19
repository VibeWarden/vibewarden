//go:build integration

package caddy

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metricsadapter "github.com/vibewarden/vibewarden/internal/adapters/metrics"
	oteladapter "github.com/vibewarden/vibewarden/internal/adapters/otel"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// newTestMetricsServer creates an OTelAdapter-backed internal metrics server for
// use in integration tests. It returns the started server and the collector
// behind it; callers are responsible for stopping the server.
//
// The collector is returned because the OTel exporter is lazy: a series only
// appears in the scrape once it has been recorded at least once. There is no
// equivalent of client_golang's always-present Go runtime collectors.
func newTestMetricsServer(t *testing.T) (*metricsadapter.Server, *metricsadapter.OTelAdapter) {
	t.Helper()
	provider, err := oteladapter.NewTestProvider(context.Background())
	if err != nil {
		t.Fatalf("NewTestProvider() error = %v", err)
	}
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	adapter, err := metricsadapter.NewOTelAdapter(provider, nil)
	if err != nil {
		t.Fatalf("NewOTelAdapter() error = %v", err)
	}

	srv := metricsadapter.NewServer(adapter.Handler(), slog.Default())
	if err := srv.Start(); err != nil {
		t.Fatalf("starting metrics server: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	})
	return srv, adapter
}

// TestAdapter_Integration_MetricsEndpoint starts Caddy with the metrics endpoint
// enabled, scrapes /_vibewarden/metrics through the proxy, and verifies the
// response is valid Prometheus text format.
func TestAdapter_Integration_MetricsEndpoint(t *testing.T) {
	// Start a minimal upstream server.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	// Start the internal metrics server backed by OTelAdapter, and record one
	// VibeWarden metric so the exporter has a series to emit.
	metricsSrv, collector := newTestMetricsServer(t)
	collector.IncRequestTotal(http.MethodGet, "200", "/")

	listenPort := findFreePort(t)
	listenAddr := fmt.Sprintf("127.0.0.1:%d", listenPort)

	cfg := &ports.ProxyConfig{
		ListenAddr:   listenAddr,
		UpstreamAddr: upstream.Listener.Addr().String(),
		Metrics: ports.MetricsProxyConfig{
			Enabled:      true,
			InternalAddr: metricsSrv.Addr(),
		},
	}

	adapter := NewAdapter(cfg, slog.Default(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startErr := make(chan error, 1)
	go func() {
		startErr <- adapter.Start(ctx)
	}()

	proxyURL := fmt.Sprintf("http://%s", listenAddr)
	if err := waitForServer(proxyURL, 5*time.Second); err != nil {
		cancel()
		t.Fatalf("proxy server did not start: %v", err)
	}

	// Scrape /_vibewarden/metrics through the proxy.
	resp, err := http.Get(proxyURL + "/_vibewarden/metrics")
	if err != nil {
		t.Fatalf("GET /_vibewarden/metrics: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading response body: %v", err)
	}

	bodyStr := string(body)

	// Verify Prometheus text format markers. The OTel exporter always emits
	// target_info with the HELP/TYPE preamble; it has no equivalent of
	// client_golang's Go runtime collectors, so there is no go_goroutines here.
	for _, marker := range []string{"# HELP", "# TYPE", "target_info"} {
		if !strings.Contains(bodyStr, marker) {
			t.Errorf("metrics response does not contain %q", marker)
		}
	}

	// The VibeWarden series recorded above must be exported. A series only
	// appears once it has been recorded: the exporter is lazy.
	if !strings.Contains(bodyStr, "vibewarden_") {
		t.Errorf("metrics response does not contain any vibewarden_ prefixed metrics; body:\n%s", bodyStr)
	}

	cancel()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()

	if err := adapter.Stop(stopCtx); err != nil {
		t.Errorf("Stop() error: %v", err)
	}
}

// TestAdapter_Integration_MetricsEndpoint_BypassesUpstream verifies that requests
// to /_vibewarden/metrics are served by the internal metrics server and do not
// reach the upstream application.
func TestAdapter_Integration_MetricsEndpoint_BypassesUpstream(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	metricsSrv, _ := newTestMetricsServer(t)

	listenPort := findFreePort(t)
	listenAddr := fmt.Sprintf("127.0.0.1:%d", listenPort)

	cfg := &ports.ProxyConfig{
		ListenAddr:   listenAddr,
		UpstreamAddr: upstream.Listener.Addr().String(),
		Metrics: ports.MetricsProxyConfig{
			Enabled:      true,
			InternalAddr: metricsSrv.Addr(),
		},
	}

	adapter := NewAdapter(cfg, slog.Default(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startErr := make(chan error, 1)
	go func() {
		startErr <- adapter.Start(ctx)
	}()

	// Poll the health endpoint (/_vibewarden/health) instead of root "/" to
	// avoid inadvertently triggering the upstream before the assertion.
	proxyURL := fmt.Sprintf("http://%s", listenAddr)
	healthURL := proxyURL + "/_vibewarden/health"
	if err := waitForServer(healthURL, 5*time.Second); err != nil {
		cancel()
		t.Fatalf("proxy server did not start: %v", err)
	}

	// At this point, the upstream must not have been called yet (health is served
	// by Caddy's static_response handler, not by the upstream).
	if upstreamCalled {
		t.Fatal("upstream was unexpectedly called during startup health poll")
	}

	resp, err := http.Get(proxyURL + "/_vibewarden/metrics")
	if err != nil {
		t.Fatalf("GET /_vibewarden/metrics: %v", err)
	}
	resp.Body.Close()

	if upstreamCalled {
		t.Error("upstream was called for /_vibewarden/metrics; expected bypass")
	}

	cancel()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()

	if err := adapter.Stop(stopCtx); err != nil {
		t.Errorf("Stop() error: %v", err)
	}
}
