package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	caddyadapter "github.com/vibewarden/vibewarden/internal/adapters/caddy"
	"github.com/vibewarden/vibewarden/internal/plugins"
	metricsplugin "github.com/vibewarden/vibewarden/internal/plugins/metrics"
)

// newRegistryWithMetricsPlugin returns a plugin registry holding one
// initialised, Prometheus-backed metrics plugin — the production arrangement
// metricsCollectorFrom reads from. InitAll is what creates the OTel adapter, so
// without it Collector() would hand back a no-op and nothing here would prove
// anything.
func newRegistryWithMetricsPlugin(t *testing.T) (*plugins.Registry, *metricsplugin.Plugin) {
	t.Helper()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	plugin := metricsplugin.New(metricsplugin.Config{
		Enabled:           true,
		PrometheusEnabled: true,
	}, logger)

	registry := plugins.NewRegistry(logger)
	registry.Register(plugin)

	if err := registry.InitAll(context.Background()); err != nil {
		t.Fatalf("InitAll() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = registry.StopAll(ctx)
	})

	return registry, plugin
}

// TestBuildRuntimeServices_WiresMetricsCollector pins the composition-root
// assignment itself: RuntimeServices.MetricsCollector must be the live
// collector of the metrics plugin in the registry.
//
// Before #483 RuntimeServices had no MetricsCollector field at all, so every
// counter emitted from a Caddy handler was a silent no-op. Every handler and
// adapter test injects its own collector through ProvisionWith or
// SetRuntimeServices, which means deleting this one line from
// buildRuntimeServices leaves the rest of the suite — including the
// slow-request integration test — green.
func TestBuildRuntimeServices_WiresMetricsCollector(t *testing.T) {
	registry, plugin := newRegistryWithMetricsPlugin(t)

	svc := buildTestRuntimeServicesWithRegistry(t, nil, registry)

	if svc.MetricsCollector == nil {
		t.Fatal("RuntimeServices.MetricsCollector is nil; every counter emitted from a Caddy handler would be a production no-op")
	}
	if svc.MetricsCollector != plugin.Collector() {
		t.Errorf("RuntimeServices.MetricsCollector = %T, want the metrics plugin's own collector %T", svc.MetricsCollector, plugin.Collector())
	}
}

// TestBuildRuntimeServices_MetricsCollectorReachesHandlerScrape is the
// behavioural half: a handler provisioned from the RuntimeServices that
// buildRuntimeServices actually returns must land its counter in the metrics
// plugin's own Prometheus output.
//
// The collector is never touched directly — the increment has to travel
// composition root -> RuntimeServices -> handler -> OTel adapter -> scrape, so
// a nil MetricsCollector shows up as a missing series rather than a passing
// structural assertion.
func TestBuildRuntimeServices_MetricsCollectorReachesHandlerScrape(t *testing.T) {
	registry, _ := newRegistryWithMetricsPlugin(t)

	svc := buildTestRuntimeServicesWithRegistry(t, nil, registry)

	handler := &caddyadapter.SlowRequestHandler{
		Config: caddyadapter.SlowRequestHandlerConfig{
			Enabled:         true,
			ThresholdMillis: 1,
		},
	}
	if err := handler.ProvisionWith(svc); err != nil {
		t.Fatalf("ProvisionWith() error = %v", err)
	}

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		return nil
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/slow-endpoint", nil)
	if err := handler.ServeHTTP(rec, req, next); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 — detection must not alter the response", rec.Code)
	}

	scraper, ok := svc.MetricsCollector.(interface{ Handler() http.Handler })
	if !ok {
		t.Fatalf("RuntimeServices.MetricsCollector is %T, which exposes no Prometheus handler; expected the metrics plugin's OTel adapter", svc.MetricsCollector)
	}

	scrape := httptest.NewRecorder()
	scraper.Handler().ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	body := scrape.Body.String()
	for _, want := range []string{
		"vibewarden_slow_requests_total",
		`scope="inbound"`,
		`method="GET"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape does not contain %q; body:\n%s", want, body)
		}
	}
}
