package events

import (
	"fmt"
	"time"
)

// Slow-request scope values. They identify which side of the sidecar produced
// the observation and appear both in the event payload and as the scope label
// on vibewarden_slow_requests_total.
const (
	// SlowScopeInbound marks a slow request that the sidecar proxied from a
	// client to the wrapped application.
	SlowScopeInbound = "inbound"

	// SlowScopeEgress marks a slow outbound call made through the egress proxy.
	SlowScopeEgress = "egress"
)

// SlowRequestParams contains the parameters needed to construct a request.slow
// event.
type SlowRequestParams struct {
	// Scope is SlowScopeInbound or SlowScopeEgress.
	Scope string

	// Method is the HTTP method of the slow request (e.g. "GET").
	Method string

	// Path is the inbound URL path. Empty for egress calls.
	Path string

	// Route is the egress route name. Empty for inbound requests.
	Route string

	// DurationSeconds is the measured round-trip duration in seconds.
	DurationSeconds float64

	// ThresholdSeconds is the resolved threshold that was exceeded, in seconds.
	ThresholdSeconds float64

	// RequestID is the inbound request identifier (X-Request-ID), when present.
	RequestID string

	// TraceID is the W3C trace-id of the active span, when present.
	TraceID string
}

// NewRequestSlow creates a request.slow event indicating that a request took
// longer than the configured slow-request threshold.
//
// The event is an observation, not an enforcement decision: Outcome is left
// empty and the request itself is unaffected. All six payload keys (scope,
// method, path, route, duration_seconds, threshold_seconds) are always set —
// the inapplicable one of path/route carries an empty string — because the v1
// schema freeze locks each payload's required set and forbids adding an
// optional field without a v2 bump.
func NewRequestSlow(params SlowRequestParams) Event {
	resource := Resource{
		Type:   ResourceTypeHTTPEndpoint,
		Path:   params.Path,
		Method: params.Method,
	}
	triggeredBy := "slow_request_handler"
	summary := fmt.Sprintf(
		"Slow inbound request: %s %s took %.3fs, over the %.3fs threshold",
		params.Method, params.Path, params.DurationSeconds, params.ThresholdSeconds,
	)

	if params.Scope == SlowScopeEgress {
		resource = Resource{
			Type:   ResourceTypeEgressRoute,
			Path:   params.Route,
			Method: params.Method,
		}
		triggeredBy = "egress_proxy"
		summary = fmt.Sprintf(
			"Slow egress request: %s via route %q took %.3fs, over the %.3fs threshold",
			params.Method, params.Route, params.DurationSeconds, params.ThresholdSeconds,
		)
	}

	return Event{
		SchemaVersion: SchemaVersion,
		EventType:     EventTypeRequestSlow,
		Timestamp:     time.Now().UTC(),
		Severity:      SeverityMedium,
		Category:      CategoryNetwork,
		AISummary:     truncateSummary(summary),
		Actor:         Actor{Type: ActorTypeSystem},
		Resource:      resource,
		RequestID:     params.RequestID,
		TraceID:       params.TraceID,
		TriggeredBy:   triggeredBy,
		Payload: map[string]any{
			"scope":             params.Scope,
			"method":            params.Method,
			"path":              params.Path,
			"route":             params.Route,
			"duration_seconds":  params.DurationSeconds,
			"threshold_seconds": params.ThresholdSeconds,
		},
	}
}

// maxAISummaryLen is the documented upper bound on AISummary length.
const maxAISummaryLen = 200

// truncateSummary caps an ai_summary at maxAISummaryLen runes so a pathological
// path or route name cannot blow past the documented limit.
func truncateSummary(s string) string {
	runes := []rune(s)
	if len(runes) <= maxAISummaryLen {
		return s
	}
	return string(runes[:maxAISummaryLen-1]) + "…"
}
