package caddy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/domain/events"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// slowSpyMetrics records IncSlowRequest calls and normalises paths the way the
// real OTel adapter does, so the target label assertions exercise the
// MetricsCollectorWithPathNormalizer path.
type slowSpyMetrics struct {
	fakeMetrics
	calls    []slowCall
	patterns map[string]string
}

type slowCall struct {
	scope  string
	target string
	method string
}

func (s *slowSpyMetrics) IncSlowRequest(scope, target, method string) {
	s.calls = append(s.calls, slowCall{scope, target, method})
}

func (s *slowSpyMetrics) NormalizePath(path string) string {
	if p, ok := s.patterns[path]; ok {
		return p
	}
	return "other"
}

var (
	_ ports.MetricsCollector                    = (*slowSpyMetrics)(nil)
	_ ports.MetricsCollectorWithPathNormalizer  = (*slowSpyMetrics)(nil)
	_ interface{ NormalizePath(string) string } = (*slowSpyMetrics)(nil)
)

// sleepingHandler is a caddyhttp.Handler that blocks for d before responding.
type sleepingHandler struct {
	d   time.Duration
	err error
}

func (s *sleepingHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) error {
	time.Sleep(s.d)
	w.WriteHeader(http.StatusOK)
	return s.err
}

// newSlowHandler builds a provisioned SlowRequestHandler with the given
// threshold and overrides plus the supplied sinks.
func newSlowHandler(t *testing.T, cfg SlowRequestHandlerConfig, svc RuntimeServices) *SlowRequestHandler {
	t.Helper()
	h := &SlowRequestHandler{Config: cfg}
	if err := h.ProvisionWith(svc); err != nil {
		t.Fatalf("ProvisionWith() error = %v", err)
	}
	return h
}

func TestSlowRequestHandler_EmitsOneEventWhenSlow(t *testing.T) {
	spyLog := &fakeEventLogger{}
	spyMetrics := &slowSpyMetrics{patterns: map[string]string{"/users/42": "/users/:id"}}

	h := newSlowHandler(t, SlowRequestHandlerConfig{
		Enabled:         true,
		ThresholdMillis: 10,
	}, RuntimeServices{
		Logger:           slog.Default(),
		EventLogger:      spyLog,
		MetricsCollector: spyMetrics,
	})

	req := httptest.NewRequest(http.MethodGet, "/users/42", nil)
	req.Header.Set("X-Request-ID", "req-abc")
	rec := httptest.NewRecorder()

	if err := h.ServeHTTP(rec, req, &sleepingHandler{d: 40 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}

	if len(spyLog.logged) != 1 {
		t.Fatalf("logged %d events, want exactly 1: %+v", len(spyLog.logged), spyLog.logged)
	}
	ev := spyLog.logged[0]
	if ev.EventType != events.EventTypeRequestSlow {
		t.Errorf("EventType = %q, want %q", ev.EventType, events.EventTypeRequestSlow)
	}
	if ev.Severity != events.SeverityMedium {
		t.Errorf("Severity = %q, want medium", ev.Severity)
	}
	if ev.RequestID != "req-abc" {
		t.Errorf("RequestID = %q, want %q", ev.RequestID, "req-abc")
	}
	if got := ev.Payload["scope"]; got != events.SlowScopeInbound {
		t.Errorf("payload[scope] = %v, want %q", got, events.SlowScopeInbound)
	}
	if got := ev.Payload["path"]; got != "/users/42" {
		t.Errorf("payload[path] = %v, want /users/42", got)
	}
	if got := ev.Payload["method"]; got != http.MethodGet {
		t.Errorf("payload[method] = %v, want GET", got)
	}
	if got, ok := ev.Payload["threshold_seconds"].(float64); !ok || got != 0.01 {
		t.Errorf("payload[threshold_seconds] = %v, want 0.01", ev.Payload["threshold_seconds"])
	}
	dur, ok := ev.Payload["duration_seconds"].(float64)
	if !ok || dur < 0.01 {
		t.Errorf("payload[duration_seconds] = %v, want > the 0.01s threshold", ev.Payload["duration_seconds"])
	}

	want := slowCall{scope: events.SlowScopeInbound, target: "/users/:id", method: http.MethodGet}
	if len(spyMetrics.calls) != 1 || spyMetrics.calls[0] != want {
		t.Errorf("IncSlowRequest calls = %+v, want exactly [%+v]", spyMetrics.calls, want)
	}
}

func TestSlowRequestHandler_FastRequestEmitsNothing(t *testing.T) {
	spyLog := &fakeEventLogger{}
	spyMetrics := &slowSpyMetrics{}

	h := newSlowHandler(t, SlowRequestHandlerConfig{
		Enabled:         true,
		ThresholdMillis: 10_000,
	}, RuntimeServices{EventLogger: spyLog, MetricsCollector: spyMetrics})

	req := httptest.NewRequest(http.MethodGet, "/fast", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}

	if len(spyLog.logged) != 0 {
		t.Errorf("logged %d events, want 0: %+v", len(spyLog.logged), spyLog.logged)
	}
	if len(spyMetrics.calls) != 0 {
		t.Errorf("IncSlowRequest calls = %+v, want none", spyMetrics.calls)
	}
}

func TestSlowRequestHandler_DisabledEmitsNothing(t *testing.T) {
	spyLog := &fakeEventLogger{}
	spyMetrics := &slowSpyMetrics{}

	h := newSlowHandler(t, SlowRequestHandlerConfig{
		Enabled:         false,
		ThresholdMillis: 1,
	}, RuntimeServices{EventLogger: spyLog, MetricsCollector: spyMetrics})

	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 20 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}

	if len(spyLog.logged) != 0 || len(spyMetrics.calls) != 0 {
		t.Errorf("disabled handler emitted events=%+v metrics=%+v", spyLog.logged, spyMetrics.calls)
	}
}

// TestSlowRequestHandler_UpgradeRequestDeclined guards the WebSocket case: a
// connection held open for hours must not emit request.slow on disconnect.
func TestSlowRequestHandler_UpgradeRequestDeclined(t *testing.T) {
	spyLog := &fakeEventLogger{}
	spyMetrics := &slowSpyMetrics{}

	h := newSlowHandler(t, SlowRequestHandlerConfig{
		Enabled:         true,
		ThresholdMillis: 1,
	}, RuntimeServices{EventLogger: spyLog, MetricsCollector: spyMetrics})

	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")

	if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 20 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}

	if len(spyLog.logged) != 0 || len(spyMetrics.calls) != 0 {
		t.Errorf("upgrade request emitted events=%+v metrics=%+v", spyLog.logged, spyMetrics.calls)
	}
}

func TestSlowRequestHandler_PathOverrideBeatsGlobal(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		sleep     time.Duration
		wantEvent bool
	}{
		{"override raises the bar", "/api/export/csv", 20 * time.Millisecond, false},
		{"override is still crossed", "/api/export/csv", 120 * time.Millisecond, true},
		{"global still applies elsewhere", "/other", 20 * time.Millisecond, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spyLog := &fakeEventLogger{}
			h := newSlowHandler(t, SlowRequestHandlerConfig{
				Enabled:         true,
				ThresholdMillis: 10,
				Overrides: []SlowRequestOverrideHandlerConfig{
					{Path: "/api/export", ThresholdMillis: 100},
				},
			}, RuntimeServices{EventLogger: spyLog})

			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: tt.sleep}); err != nil {
				t.Fatalf("ServeHTTP() error = %v", err)
			}

			gotEvent := len(spyLog.logged) == 1
			if gotEvent != tt.wantEvent {
				t.Errorf("emitted = %v (%d events), want %v", gotEvent, len(spyLog.logged), tt.wantEvent)
			}
		})
	}
}

func TestSlowRequestHandler_NilSinksDegradeGracefully(t *testing.T) {
	tests := []struct {
		name string
		svc  RuntimeServices
	}{
		{"nil event logger", RuntimeServices{MetricsCollector: &slowSpyMetrics{}}},
		{"nil metrics collector", RuntimeServices{EventLogger: &fakeEventLogger{}}},
		{"both nil", RuntimeServices{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newSlowHandler(t, SlowRequestHandlerConfig{
				Enabled:         true,
				ThresholdMillis: 1,
			}, tt.svc)

			req := httptest.NewRequest(http.MethodGet, "/slow", nil)
			if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 10 * time.Millisecond}); err != nil {
				t.Fatalf("ServeHTTP() error = %v", err)
			}
		})
	}
}

// TestSlowRequestHandler_NilMetricsStillEmitsEvent and its sibling prove the two
// sinks are independent, not an all-or-nothing block.
func TestSlowRequestHandler_NilMetricsStillEmitsEvent(t *testing.T) {
	spyLog := &fakeEventLogger{}
	h := newSlowHandler(t, SlowRequestHandlerConfig{Enabled: true, ThresholdMillis: 1},
		RuntimeServices{EventLogger: spyLog})

	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 10 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}
	if len(spyLog.logged) != 1 {
		t.Errorf("logged %d events, want 1", len(spyLog.logged))
	}
}

func TestSlowRequestHandler_NilEventLoggerStillIncrementsCounter(t *testing.T) {
	spyMetrics := &slowSpyMetrics{}
	h := newSlowHandler(t, SlowRequestHandlerConfig{Enabled: true, ThresholdMillis: 1},
		RuntimeServices{MetricsCollector: spyMetrics})

	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 10 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v", err)
	}
	if len(spyMetrics.calls) != 1 {
		t.Errorf("IncSlowRequest calls = %+v, want 1", spyMetrics.calls)
	}
}

// TestSlowRequestHandler_CollectorWithoutNormalizerFallsBack guards the label
// cardinality rule: a collector that cannot normalise must not cause the raw
// request path to be used as the target label.
func TestSlowRequestHandler_CollectorWithoutNormalizerFallsBack(t *testing.T) {
	plain := &fakeMetrics{}
	h := newSlowHandler(t, SlowRequestHandlerConfig{Enabled: true, ThresholdMillis: 1},
		RuntimeServices{MetricsCollector: plain})

	if got := h.normalizePath("/users/42"); got != unnormalizedTarget {
		t.Errorf("normalizePath() = %q, want %q", got, unnormalizedTarget)
	}
}

func TestSlowRequestHandler_PropagatesNextError(t *testing.T) {
	wantErr := errors.New("downstream boom")
	spyLog := &fakeEventLogger{}

	h := newSlowHandler(t, SlowRequestHandlerConfig{Enabled: true, ThresholdMillis: 1},
		RuntimeServices{EventLogger: spyLog})

	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	err := h.ServeHTTP(httptest.NewRecorder(), req, &sleepingHandler{d: 10 * time.Millisecond, err: wantErr})

	if !errors.Is(err, wantErr) {
		t.Errorf("ServeHTTP() error = %v, want %v", err, wantErr)
	}
	if len(spyLog.logged) != 1 {
		t.Errorf("logged %d events, want 1 — timing must still happen on an error", len(spyLog.logged))
	}
}

// erroringEventLogger always fails, exercising the best-effort logging branch.
type erroringEventLogger struct{ calls int }

func (e *erroringEventLogger) Log(_ context.Context, _ events.Event) error {
	e.calls++
	return errors.New("sink unavailable")
}

func TestSlowRequestHandler_EventLoggerErrorDoesNotAffectResponse(t *testing.T) {
	sink := &erroringEventLogger{}
	spyMetrics := &slowSpyMetrics{}

	h := newSlowHandler(t, SlowRequestHandlerConfig{Enabled: true, ThresholdMillis: 1},
		RuntimeServices{EventLogger: sink, MetricsCollector: spyMetrics})

	req := httptest.NewRequest(http.MethodGet, "/slow", nil)
	rec := httptest.NewRecorder()
	if err := h.ServeHTTP(rec, req, &sleepingHandler{d: 10 * time.Millisecond}); err != nil {
		t.Fatalf("ServeHTTP() error = %v, want nil — a sink failure must not reach the client", err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if sink.calls != 1 {
		t.Errorf("event logger called %d times, want 1", sink.calls)
	}
	if len(spyMetrics.calls) != 1 {
		t.Errorf("counter should still be incremented, calls = %+v", spyMetrics.calls)
	}
}

func TestBuildSlowRequestHandlerJSON(t *testing.T) {
	t.Run("disabled returns nil", func(t *testing.T) {
		got, err := buildSlowRequestHandlerJSON(ports.SlowRequestConfig{Enabled: false, Threshold: time.Second})
		if err != nil {
			t.Fatalf("buildSlowRequestHandlerJSON() error = %v", err)
		}
		if got != nil {
			t.Errorf("buildSlowRequestHandlerJSON() = %v, want nil for a disabled config", got)
		}
	})

	t.Run("round-trips into the handler config", func(t *testing.T) {
		frag, err := buildSlowRequestHandlerJSON(ports.SlowRequestConfig{
			Enabled:   true,
			Threshold: 5 * time.Second,
			PathOverrides: []ports.SlowRequestPathOverride{
				{Path: "/api/export", Threshold: 30 * time.Second},
			},
			// Route overrides belong to the egress proxy and must not leak
			// into the Caddy handler config.
			RouteOverrides: []ports.SlowRequestRouteOverride{
				{Route: "openai", Threshold: time.Minute},
			},
		})
		if err != nil {
			t.Fatalf("buildSlowRequestHandlerJSON() error = %v", err)
		}
		if frag["handler"] != "vibewarden_slow_request" {
			t.Errorf("handler = %v, want vibewarden_slow_request", frag["handler"])
		}

		raw, ok := frag["config"].(json.RawMessage)
		if !ok {
			t.Fatalf("config is %T, want json.RawMessage", frag["config"])
		}

		var decoded SlowRequestHandlerConfig
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshaling handler config: %v", err)
		}

		if !decoded.Enabled {
			t.Error("decoded.Enabled = false, want true")
		}
		if decoded.ThresholdMillis != 5000 {
			t.Errorf("decoded.ThresholdMillis = %d, want 5000", decoded.ThresholdMillis)
		}
		if len(decoded.Overrides) != 1 {
			t.Fatalf("decoded.Overrides = %+v, want exactly the path override", decoded.Overrides)
		}
		if decoded.Overrides[0].Path != "/api/export" || decoded.Overrides[0].ThresholdMillis != 30_000 {
			t.Errorf("decoded.Overrides[0] = %+v, want {/api/export 30000}", decoded.Overrides[0])
		}

		// And the decoded config must rebuild the same thresholds.
		h := &SlowRequestHandler{Config: decoded}
		if err := h.ProvisionWith(RuntimeServices{}); err != nil {
			t.Fatalf("ProvisionWith() error = %v", err)
		}
		if v := h.thresholds.EvaluatePath("/api/export/csv", 20*time.Second); v.Slow {
			t.Errorf("20s on /api/export should not be slow under a 30s override: %+v", v)
		}
		if v := h.thresholds.EvaluatePath("/other", 6*time.Second); !v.Slow {
			t.Errorf("6s on /other should be slow under the 5s global: %+v", v)
		}
	})
}
