package egress_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	egressadapter "github.com/vibewarden/vibewarden/internal/adapters/egress"
	domainegress "github.com/vibewarden/vibewarden/internal/domain/egress"
	"github.com/vibewarden/vibewarden/internal/domain/events"
	"github.com/vibewarden/vibewarden/internal/domain/latency"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// newSlowAwareProxy builds a Proxy with slow-request thresholds wired in. It
// does not listen; tests drive HandleRequest directly.
func newSlowAwareProxy(
	t *testing.T,
	routes []domainegress.Route,
	client *http.Client,
	thresholds latency.Thresholds,
	metrics ports.MetricsCollector,
	logger ports.EventLogger,
) *egressadapter.Proxy {
	t.Helper()
	cfg := egressadapter.ProxyConfig{
		Listen:         "127.0.0.1:0",
		DefaultPolicy:  domainegress.PolicyDeny,
		DefaultTimeout: 5 * time.Second,
		Routes:         routes,
		AllowInsecure:  true,
		Metrics:        metrics,
		EventLogger:    logger,
		SlowRequest:    thresholds,
	}
	return egressadapter.NewProxy(cfg, egressadapter.NewRouteResolver(routes), client, nil)
}

// countEvents returns how many logged events have the given type.
func countEvents(evs []events.Event, eventType string) int {
	var n int
	for _, ev := range evs {
		if ev.EventType == eventType {
			n++
		}
	}
	return n
}

// TestEgress_SlowCall_EmitsDistinctRequestSlowEvent verifies that a slow egress
// call produces BOTH egress.response and request.slow. They are deliberately
// separate events: folding a slow flag into egress.response would need a v2
// schema bump (ADR-121).
func TestEgress_SlowCall_EmitsDistinctRequestSlowEvent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	route := newTestRoute(t, "slow-api", upstream.URL+"/*")
	mc := &fakeMetricsCollector{}
	el := &fakeObsEventLogger{}

	proxy := newSlowAwareProxy(t, []domainegress.Route{route}, upstream.Client(),
		latency.NewThresholds(10*time.Millisecond, nil, nil), mc, el)

	req, err := domainegress.NewEgressRequest("POST", upstream.URL+"/chat", nil, nil)
	if err != nil {
		t.Fatalf("NewEgressRequest: %v", err)
	}
	if _, err := proxy.HandleRequest(context.Background(), req); err != nil {
		t.Fatalf("HandleRequest returned unexpected error: %v", err)
	}

	logged := el.Snapshot()
	if got := countEvents(logged, events.EventTypeEgressResponse); got != 1 {
		t.Errorf("egress.response events = %d, want 1 (types: %v)", got, el.EventTypes())
	}
	if got := countEvents(logged, events.EventTypeRequestSlow); got != 1 {
		t.Fatalf("request.slow events = %d, want 1 (types: %v)", got, el.EventTypes())
	}

	var slow events.Event
	for _, ev := range logged {
		if ev.EventType == events.EventTypeRequestSlow {
			slow = ev
		}
	}

	if slow.Severity != events.SeverityMedium {
		t.Errorf("Severity = %q, want medium", slow.Severity)
	}
	if got := slow.Payload["scope"]; got != events.SlowScopeEgress {
		t.Errorf("payload[scope] = %v, want egress", got)
	}
	if got := slow.Payload["route"]; got != "slow-api" {
		t.Errorf("payload[route] = %v, want slow-api", got)
	}
	if got := slow.Payload["path"]; got != "" {
		t.Errorf("payload[path] = %v, want empty for an egress call", got)
	}
	if got := slow.Payload["method"]; got != "POST" {
		t.Errorf("payload[method] = %v, want POST", got)
	}
	if got, ok := slow.Payload["threshold_seconds"].(float64); !ok || got != 0.01 {
		t.Errorf("payload[threshold_seconds] = %v, want 0.01", slow.Payload["threshold_seconds"])
	}

	want := slowRequestCall{scope: events.SlowScopeEgress, target: "slow-api", method: "POST"}
	calls := mc.SlowRequests()
	if len(calls) != 1 || calls[0] != want {
		t.Errorf("IncSlowRequest calls = %+v, want exactly [%+v]", calls, want)
	}
}

// TestEgress_FastCall_EmitsOnlyEgressResponse is the negative control.
func TestEgress_FastCall_EmitsOnlyEgressResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	route := newTestRoute(t, "fast-api", upstream.URL+"/*")
	mc := &fakeMetricsCollector{}
	el := &fakeObsEventLogger{}

	proxy := newSlowAwareProxy(t, []domainegress.Route{route}, upstream.Client(),
		latency.NewThresholds(time.Minute, nil, nil), mc, el)

	req, err := domainegress.NewEgressRequest("GET", upstream.URL+"/ping", nil, nil)
	if err != nil {
		t.Fatalf("NewEgressRequest: %v", err)
	}
	if _, err := proxy.HandleRequest(context.Background(), req); err != nil {
		t.Fatalf("HandleRequest returned unexpected error: %v", err)
	}

	if got := countEvents(el.Snapshot(), events.EventTypeRequestSlow); got != 0 {
		t.Errorf("request.slow events = %d, want 0 (types: %v)", got, el.EventTypes())
	}
	if got := len(mc.SlowRequests()); got != 0 {
		t.Errorf("IncSlowRequest calls = %d, want 0", got)
	}
}

// TestEgress_PerRouteOverrideBeatsGlobal covers the case the ADR calls
// load-bearing: a 5s global would otherwise fire on every LLM call, so a
// per-route override must win.
func TestEgress_PerRouteOverrideBeatsGlobal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	tests := []struct {
		name          string
		routeName     string
		overrideRoute string
		wantSlow      bool
	}{
		{"override raises the bar for its own route", "openai", "openai", false},
		{"other routes keep the global threshold", "stripe", "openai", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route := newTestRoute(t, tt.routeName, upstream.URL+"/*")
			mc := &fakeMetricsCollector{}
			el := &fakeObsEventLogger{}

			thresholds := latency.NewThresholds(
				10*time.Millisecond,
				nil,
				[]latency.RouteThreshold{{Route: tt.overrideRoute, Threshold: time.Minute}},
			)

			proxy := newSlowAwareProxy(t, []domainegress.Route{route}, upstream.Client(), thresholds, mc, el)

			req, err := domainegress.NewEgressRequest("POST", upstream.URL+"/chat", nil, nil)
			if err != nil {
				t.Fatalf("NewEgressRequest: %v", err)
			}
			if _, err := proxy.HandleRequest(context.Background(), req); err != nil {
				t.Fatalf("HandleRequest returned unexpected error: %v", err)
			}

			gotSlow := countEvents(el.Snapshot(), events.EventTypeRequestSlow) == 1
			if gotSlow != tt.wantSlow {
				t.Errorf("request.slow emitted = %v, want %v (types: %v)", gotSlow, tt.wantSlow, el.EventTypes())
			}
			if gotCalls := len(mc.SlowRequests()); (gotCalls == 1) != tt.wantSlow {
				t.Errorf("IncSlowRequest calls = %d, want slow = %v", gotCalls, tt.wantSlow)
			}
		})
	}
}

// TestEgress_TransportError_EmitsNoRequestSlow pins the deliberate omission
// from recordEgressError: a failed call already emits egress.error at high
// severity, and a second medium event for the same failure is noise.
func TestEgress_TransportError_EmitsNoRequestSlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	upstreamURL := upstream.URL
	client := upstream.Client()
	upstream.Close() // Make the upstream unreachable.

	route := newTestRoute(t, "dead-api", upstreamURL+"/*")
	mc := &fakeMetricsCollector{}
	el := &fakeObsEventLogger{}

	// Threshold of 1ns: anything at all would be "slow" if the error path
	// evaluated thresholds.
	proxy := newSlowAwareProxy(t, []domainegress.Route{route}, client,
		latency.NewThresholds(time.Nanosecond, nil, nil), mc, el)

	req, err := domainegress.NewEgressRequest("GET", upstreamURL+"/resource", nil, nil)
	if err != nil {
		t.Fatalf("NewEgressRequest: %v", err)
	}
	if _, err := proxy.HandleRequest(context.Background(), req); err == nil {
		t.Fatal("expected a transport error from the closed upstream")
	}

	if got := countEvents(el.Snapshot(), events.EventTypeRequestSlow); got != 0 {
		t.Errorf("request.slow events = %d, want 0 on a transport error (types: %v)", got, el.EventTypes())
	}
	if got := len(mc.SlowRequests()); got != 0 {
		t.Errorf("IncSlowRequest calls = %d, want 0 on a transport error", got)
	}
}

// TestEgress_ZeroThresholdsNeverSlow proves the zero value is safe: the egress
// proxy must behave exactly as it did before #483 when the block is disabled.
func TestEgress_ZeroThresholdsNeverSlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	route := newTestRoute(t, "api", upstream.URL+"/*")
	mc := &fakeMetricsCollector{}
	el := &fakeObsEventLogger{}

	proxy := newSlowAwareProxy(t, []domainegress.Route{route}, upstream.Client(),
		latency.Thresholds{}, mc, el)

	req, err := domainegress.NewEgressRequest("GET", upstream.URL+"/x", nil, nil)
	if err != nil {
		t.Fatalf("NewEgressRequest: %v", err)
	}
	if _, err := proxy.HandleRequest(context.Background(), req); err != nil {
		t.Fatalf("HandleRequest returned unexpected error: %v", err)
	}

	if got := countEvents(el.Snapshot(), events.EventTypeRequestSlow); got != 0 {
		t.Errorf("request.slow events = %d, want 0 for the zero value", got)
	}
}

// TestEgress_SetMetrics_WiresCollectorAfterConstruction covers the post-Init
// injection path used by wireMetricsCollector: the collector does not exist
// when the Proxy is built.
func TestEgress_SetMetrics_WiresCollectorAfterConstruction(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(30 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	route := newTestRoute(t, "late-api", upstream.URL+"/*")
	el := &fakeObsEventLogger{}

	proxy := newSlowAwareProxy(t, []domainegress.Route{route}, upstream.Client(),
		latency.NewThresholds(time.Millisecond, nil, nil), nil, el)

	mc := &fakeMetricsCollector{}
	proxy.SetMetrics(mc)

	req, err := domainegress.NewEgressRequest("GET", upstream.URL+"/x", nil, nil)
	if err != nil {
		t.Fatalf("NewEgressRequest: %v", err)
	}
	if _, err := proxy.HandleRequest(context.Background(), req); err != nil {
		t.Fatalf("HandleRequest returned unexpected error: %v", err)
	}

	if got := len(mc.SlowRequests()); got != 1 {
		t.Errorf("IncSlowRequest calls = %d, want 1 after SetMetrics", got)
	}
	// The egress request counter must now be live too — SetMetrics is also what
	// brings the previously-dead vibewarden_egress_* series up.
	if got := len(mc.RequestTotals()); got != 1 {
		t.Errorf("IncEgressRequestTotal calls = %d, want 1 after SetMetrics", got)
	}
}
