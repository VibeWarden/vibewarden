// Package caddy implements the ProxyServer port using embedded Caddy.
package caddy

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	gocaddy "github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/vibewarden/vibewarden/internal/domain/events"
	"github.com/vibewarden/vibewarden/internal/domain/latency"
	"github.com/vibewarden/vibewarden/internal/middleware"
	"github.com/vibewarden/vibewarden/internal/ports"
)

func init() {
	gocaddy.RegisterModule(SlowRequestHandler{})
}

// unnormalizedTarget is the counter target used when the metrics collector
// cannot normalise a path. It is the same value OTelAdapter.NormalizePath
// returns for a path that matches no configured pattern, so the label never
// carries a raw request path.
const unnormalizedTarget = "other"

// SlowRequestOverrideHandlerConfig is the JSON-serialisable form of a single
// per-path slow-request threshold override.
type SlowRequestOverrideHandlerConfig struct {
	// Path is the URL path prefix to match (e.g. "/api/export").
	Path string `json:"path"`

	// ThresholdMillis is the threshold for this path in milliseconds.
	ThresholdMillis int64 `json:"threshold_ms"`
}

// SlowRequestHandlerConfig is the JSON-serialisable configuration for the
// SlowRequestHandler Caddy module. It is embedded in the Caddy JSON config
// under the "config" key of the "vibewarden_slow_request" handler entry.
//
// Thresholds are carried as integer milliseconds so the JSON config stays
// exact; Go duration strings would need a custom unmarshaller and floating
// seconds would not round-trip.
//
// Only path overrides appear here. Route overrides apply to the egress proxy,
// which is not part of the Caddy handler chain.
type SlowRequestHandlerConfig struct {
	// Enabled toggles detection. When false, ServeHTTP tail-calls next
	// without timing anything.
	Enabled bool `json:"enabled"`

	// ThresholdMillis is the global threshold in milliseconds. A value of 0 or
	// less means requests that match no override are never reported slow.
	ThresholdMillis int64 `json:"threshold_ms"`

	// Overrides defines per-path thresholds that take precedence over
	// ThresholdMillis. The longest matching prefix wins.
	Overrides []SlowRequestOverrideHandlerConfig `json:"overrides,omitempty"`
}

// SlowRequestHandler is a Caddy HTTP middleware module that times the full
// downstream chain (including the reverse proxy) and, when the elapsed time
// exceeds the configured threshold, emits a request.slow structured event and
// increments vibewarden_slow_requests_total.
//
// It never alters the response: the error returned by next is propagated
// verbatim, and emission failures are logged rather than surfaced to the client.
//
// The handler deliberately does not wrap http.ResponseWriter — it needs only a
// clock — which keeps it clear of the Unwrap/Flush/Hijack hazard class that
// ADR-118 and test/architecture/response_writer_flush_test.go police.
//
// Protocol-upgrade requests (WebSocket, h2c) are declined before timing starts:
// a connection held open for hours is not a slow request, and timing it would
// emit request.slow on every disconnect. Streaming responses are knowingly not
// excluded — the content type is not knowable before the response starts — so a
// long-lived text/event-stream path needs a per-path override.
//
// The module is registered under the name "vibewarden_slow_request" and
// referenced from the Caddy JSON configuration as:
//
//	{"handler": "vibewarden_slow_request", ...}
type SlowRequestHandler struct {
	// Config holds the slow-request configuration, populated by Caddy's JSON
	// unmarshaller during the Provision lifecycle.
	Config SlowRequestHandlerConfig `json:"config"`

	// thresholds is the resolved value object built from Config in Provision.
	thresholds latency.Thresholds

	// logger is used to report event-emission failures.
	logger *slog.Logger

	// eventLogger emits structured request.slow events. May be nil.
	eventLogger ports.EventLogger

	// metrics records the slow-request counter. May be nil.
	metrics ports.MetricsCollector
}

// CaddyModule returns the module metadata used to register it with Caddy.
func (SlowRequestHandler) CaddyModule() gocaddy.ModuleInfo {
	return gocaddy.ModuleInfo{
		ID:  "http.handlers.vibewarden_slow_request",
		New: func() gocaddy.Module { return new(SlowRequestHandler) },
	}
}

// Provision implements gocaddy.Provisioner. It reads services from the
// composition-root registry and forwards to ProvisionWith. Production code path.
func (h *SlowRequestHandler) Provision(_ gocaddy.Context) error {
	return h.ProvisionWith(currentServices())
}

// ProvisionWith initialises the handler with explicit services. Tests call this
// directly with fake services; production calls it via Provision.
func (h *SlowRequestHandler) ProvisionWith(services RuntimeServices) error {
	h.logger = services.Logger
	if h.logger == nil {
		h.logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	h.eventLogger = services.EventLogger
	h.metrics = services.MetricsCollector
	h.thresholds = h.buildThresholds()
	return nil
}

// buildThresholds converts the JSON handler config into the domain value object.
// A disabled block collapses to the zero value, which never reports slow.
func (h *SlowRequestHandler) buildThresholds() latency.Thresholds {
	if !h.Config.Enabled {
		return latency.Thresholds{}
	}

	paths := make([]latency.PathThreshold, 0, len(h.Config.Overrides))
	for _, ov := range h.Config.Overrides {
		paths = append(paths, latency.PathThreshold{
			Prefix:    ov.Path,
			Threshold: time.Duration(ov.ThresholdMillis) * time.Millisecond,
		})
	}

	return latency.NewThresholds(
		time.Duration(h.Config.ThresholdMillis)*time.Millisecond,
		paths,
		nil,
	)
}

// ServeHTTP implements caddyhttp.MiddlewareHandler. It times next.ServeHTTP and
// reports the request when the elapsed time exceeds the resolved threshold.
func (h *SlowRequestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	if !h.Config.Enabled || middleware.IsUpgradeRequest(r) {
		return next.ServeHTTP(w, r)
	}

	start := time.Now()
	err := next.ServeHTTP(w, r)
	elapsed := time.Since(start)

	if v := h.thresholds.EvaluatePath(r.URL.Path, elapsed); v.Slow {
		h.report(r, elapsed, v.Threshold)
	}

	return err
}

// report emits the request.slow event and increments the counter. Both sinks
// are optional and independent: a nil event logger still increments the counter
// and a nil collector still emits the event. Neither can affect the response.
func (h *SlowRequestHandler) report(r *http.Request, elapsed, threshold time.Duration) {
	if h.eventLogger != nil {
		ev := events.NewRequestSlow(events.SlowRequestParams{
			Scope:            events.SlowScopeInbound,
			Method:           r.Method,
			Path:             r.URL.Path,
			DurationSeconds:  elapsed.Seconds(),
			ThresholdSeconds: threshold.Seconds(),
			RequestID:        r.Header.Get("X-Request-ID"),
			TraceID:          middleware.TraceIDFromContext(r.Context()),
		})
		if logErr := h.eventLogger.Log(r.Context(), ev); logErr != nil {
			h.logger.Error("slow_request: failed to emit request.slow event",
				slog.String("error", logErr.Error()),
			)
		}
	}

	if h.metrics != nil {
		h.metrics.IncSlowRequest(events.SlowScopeInbound, h.normalizePath(r.URL.Path), r.Method)
	}
}

// normalizePath resolves the low-cardinality counter target for path. It reuses
// the metrics subsystem's own pattern set so the target label matches the
// path_pattern label on vibewarden_requests_total exactly; when the collector
// does not expose normalisation it degrades to "other" rather than leaking a
// raw path into the label set.
func (h *SlowRequestHandler) normalizePath(path string) string {
	if n, ok := h.metrics.(ports.MetricsCollectorWithPathNormalizer); ok {
		return n.NormalizePath(path)
	}
	return unnormalizedTarget
}

// buildSlowRequestHandlerJSON serialises a ports.SlowRequestConfig to the Caddy
// handler JSON fragment used in BuildCaddyConfig. Returns nil when detection is
// disabled, in which case the caller should skip this handler entirely so that
// no timing code sits in the request path.
func buildSlowRequestHandlerJSON(cfg ports.SlowRequestConfig) (map[string]any, error) {
	if !cfg.Enabled {
		return nil, nil
	}

	handlerCfg := SlowRequestHandlerConfig{
		Enabled:         true,
		ThresholdMillis: cfg.Threshold.Milliseconds(),
	}

	for _, ov := range cfg.PathOverrides {
		handlerCfg.Overrides = append(handlerCfg.Overrides, SlowRequestOverrideHandlerConfig{
			Path:            ov.Path,
			ThresholdMillis: ov.Threshold.Milliseconds(),
		})
	}

	cfgBytes, err := json.Marshal(handlerCfg)
	if err != nil {
		return nil, fmt.Errorf("marshaling slow request handler config: %w", err)
	}

	return map[string]any{
		"handler": "vibewarden_slow_request",
		"config":  json.RawMessage(cfgBytes),
	}, nil
}

// Interface guards — ensure SlowRequestHandler satisfies required Caddy
// interfaces at compile time.
var (
	_ gocaddy.Provisioner         = (*SlowRequestHandler)(nil)
	_ caddyhttp.MiddlewareHandler = (*SlowRequestHandler)(nil)
)
