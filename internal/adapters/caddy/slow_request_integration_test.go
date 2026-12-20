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

	"github.com/vibewarden/vibewarden/internal/domain/events"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// TestSlowRequestHandler_Integration_CounterReachesScrape drives one real
// request through an embedded Caddy whose upstream is deliberately slower than
// the configured threshold, then scrapes /_vibewarden/metrics and asserts the
// vibewarden_slow_requests_total series is there with scope="inbound".
//
// Unlike metrics_integration_test.go this test must NOT touch the collector
// directly. The whole point is to prove that the handler chain reaches the
// collector at all: before #483 RuntimeServices had no MetricsCollector field,
// so every counter emitted from a Caddy handler was a silent no-op, and the
// pre-existing scrape test passed only because it called IncRequestTotal by
// hand. A structural assertion on the Caddy config JSON would not have caught
// that; this does.
func TestSlowRequestHandler_Integration_CounterReachesScrape(t *testing.T) {
	const (
		threshold    = 50 * time.Millisecond
		upstreamWait = 250 * time.Millisecond
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(upstreamWait)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	metricsSrv, collector := newTestMetricsServer(t)

	// Publish the collector exactly as the composition root does, before
	// caddy.Load triggers Provision.
	spyLog := &fakeEventLogger{}
	SetRuntimeServices(RuntimeServices{
		Logger:           slog.Default(),
		EventLogger:      spyLog,
		MetricsCollector: collector,
	})
	t.Cleanup(func() { SetRuntimeServices(RuntimeServices{}) })

	listenAddr := fmt.Sprintf("127.0.0.1:%d", findFreePort(t))

	cfg := &ports.ProxyConfig{
		ListenAddr:   listenAddr,
		UpstreamAddr: upstream.Listener.Addr().String(),
		Metrics: ports.MetricsProxyConfig{
			Enabled:      true,
			InternalAddr: metricsSrv.Addr(),
		},
		SlowRequest: ports.SlowRequestConfig{
			Enabled:   true,
			Threshold: threshold,
		},
	}

	adapter := NewAdapter(cfg, slog.Default(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = adapter.Start(ctx) }()

	proxyURL := "http://" + listenAddr
	if err := waitForServer(proxyURL+"/_vibewarden/health", 5*time.Second); err != nil {
		cancel()
		t.Fatalf("proxy server did not start: %v", err)
	}

	// Drive one real request through the full chain. The upstream sleeps well
	// past the threshold, so the handler must report it.
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(proxyURL + "/slow-endpoint")
	if err != nil {
		t.Fatalf("GET /slow-endpoint: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200 — detection must not alter the response", resp.StatusCode)
	}

	// Scrape through the proxy's own metrics route.
	scrape, err := http.Get(proxyURL + "/_vibewarden/metrics")
	if err != nil {
		t.Fatalf("GET /_vibewarden/metrics: %v", err)
	}
	body, err := io.ReadAll(scrape.Body)
	scrape.Body.Close()
	if err != nil {
		t.Fatalf("reading scrape body: %v", err)
	}

	bodyStr := string(body)
	for _, want := range []string{
		"vibewarden_slow_requests_total",
		`scope="inbound"`,
		`method="GET"`,
	} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("scrape does not contain %q; body:\n%s", want, bodyStr)
		}
	}

	// The structured event must have been emitted through the same chain.
	var found bool
	for _, ev := range spyLog.logged {
		if ev.EventType == events.EventTypeRequestSlow {
			found = true
			if got := ev.Payload["path"]; got != "/slow-endpoint" {
				t.Errorf("payload[path] = %v, want /slow-endpoint", got)
			}
			if got := ev.Payload["scope"]; got != events.SlowScopeInbound {
				t.Errorf("payload[scope] = %v, want inbound", got)
			}
		}
	}
	if !found {
		t.Errorf("no request.slow event was emitted; got %d events", len(spyLog.logged))
	}

	cancel()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := adapter.Stop(stopCtx); err != nil {
		t.Errorf("Stop() error: %v", err)
	}
}

// TestSlowRequestHandler_Integration_FastRequestEmitsNothing is the negative
// control: with a high threshold the same chain must leave the counter absent
// from the scrape entirely.
func TestSlowRequestHandler_Integration_FastRequestEmitsNothing(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	metricsSrv, collector := newTestMetricsServer(t)

	spyLog := &fakeEventLogger{}
	SetRuntimeServices(RuntimeServices{
		Logger:           slog.Default(),
		EventLogger:      spyLog,
		MetricsCollector: collector,
	})
	t.Cleanup(func() { SetRuntimeServices(RuntimeServices{}) })

	listenAddr := fmt.Sprintf("127.0.0.1:%d", findFreePort(t))

	cfg := &ports.ProxyConfig{
		ListenAddr:   listenAddr,
		UpstreamAddr: upstream.Listener.Addr().String(),
		Metrics: ports.MetricsProxyConfig{
			Enabled:      true,
			InternalAddr: metricsSrv.Addr(),
		},
		SlowRequest: ports.SlowRequestConfig{
			Enabled:   true,
			Threshold: time.Minute,
		},
	}

	adapter := NewAdapter(cfg, slog.Default(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = adapter.Start(ctx) }()

	proxyURL := "http://" + listenAddr
	if err := waitForServer(proxyURL+"/_vibewarden/health", 5*time.Second); err != nil {
		cancel()
		t.Fatalf("proxy server did not start: %v", err)
	}

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(proxyURL + "/fast-endpoint")
	if err != nil {
		t.Fatalf("GET /fast-endpoint: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	scrape, err := http.Get(proxyURL + "/_vibewarden/metrics")
	if err != nil {
		t.Fatalf("GET /_vibewarden/metrics: %v", err)
	}
	body, err := io.ReadAll(scrape.Body)
	scrape.Body.Close()
	if err != nil {
		t.Fatalf("reading scrape body: %v", err)
	}

	if strings.Contains(string(body), "vibewarden_slow_requests_total") {
		t.Errorf("scrape contains vibewarden_slow_requests_total for a fast request; body:\n%s", body)
	}
	for _, ev := range spyLog.logged {
		if ev.EventType == events.EventTypeRequestSlow {
			t.Errorf("request.slow emitted for a fast request: %+v", ev)
		}
	}

	cancel()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := adapter.Stop(stopCtx); err != nil {
		t.Errorf("Stop() error: %v", err)
	}
}
