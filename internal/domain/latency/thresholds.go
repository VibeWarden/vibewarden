// Package latency models slow-request detection thresholds.
//
// The package is pure: it has zero dependencies outside the Go standard
// library and performs no I/O. Threshold resolution is a value-object
// computation so the interesting logic can be table-tested without HTTP, Caddy
// or a clock.
package latency

import (
	"strings"
	"time"
)

// PathThreshold is an immutable inbound override entry. It applies to every
// request whose URL path starts with Prefix.
type PathThreshold struct {
	// Prefix is the URL path prefix this override matches (e.g. "/api/export").
	Prefix string

	// Threshold is the latency above which a matching request is slow.
	// A value of zero or less means requests matching Prefix are never slow.
	Threshold time.Duration
}

// RouteThreshold is an immutable egress override entry. It applies to the
// egress route whose name equals Route exactly.
type RouteThreshold struct {
	// Route is the egress route name this override matches (e.g. "openai").
	Route string

	// Threshold is the latency above which a call on Route is slow.
	// A value of zero or less means calls on Route are never slow.
	Threshold time.Duration
}

// Thresholds is an immutable value object resolving the effective slow-request
// threshold for an inbound path or an egress route.
//
// The zero value is usable and never reports a request as slow, which is also
// what a disabled slow_request config block degrades to.
type Thresholds struct {
	global time.Duration
	paths  []PathThreshold
	routes []RouteThreshold
}

// Verdict is the result of evaluating one request against the thresholds.
type Verdict struct {
	// Slow is true when the measured duration exceeded the resolved threshold.
	Slow bool

	// Threshold is the threshold that was applied. Callers put this in the
	// event payload instead of resolving it a second time.
	Threshold time.Duration
}

// NewThresholds returns an immutable Thresholds from a global threshold and the
// per-path and per-route overrides. The override slices are copied, so later
// mutation of the caller's slices cannot change the returned value.
//
// A global threshold of zero or less disables detection for everything that
// does not match an override.
func NewThresholds(global time.Duration, paths []PathThreshold, routes []RouteThreshold) Thresholds {
	t := Thresholds{global: global}
	if len(paths) > 0 {
		t.paths = make([]PathThreshold, len(paths))
		copy(t.paths, paths)
	}
	if len(routes) > 0 {
		t.routes = make([]RouteThreshold, len(routes))
		copy(t.routes, routes)
	}
	return t
}

// Global returns the global threshold applied when no override matches.
func (t Thresholds) Global() time.Duration { return t.global }

// EvaluatePath resolves the threshold for an inbound request path and compares
// it against d. The longest matching path prefix wins; when no override matches
// the global threshold applies.
//
// A resolved threshold of zero or less never reports slow. A duration exactly
// equal to the threshold is not slow — the comparison is strictly greater.
func (t Thresholds) EvaluatePath(path string, d time.Duration) Verdict {
	threshold := t.global

	bestLen := -1
	for _, p := range t.paths {
		if strings.HasPrefix(path, p.Prefix) && len(p.Prefix) > bestLen {
			bestLen = len(p.Prefix)
			threshold = p.Threshold
		}
	}

	return verdict(threshold, d)
}

// EvaluateRoute resolves the threshold for an egress route name and compares it
// against d. The route name is matched exactly; when no override matches the
// global threshold applies.
//
// A resolved threshold of zero or less never reports slow. A duration exactly
// equal to the threshold is not slow — the comparison is strictly greater.
func (t Thresholds) EvaluateRoute(route string, d time.Duration) Verdict {
	threshold := t.global

	for _, r := range t.routes {
		if r.Route == route {
			threshold = r.Threshold
			break
		}
	}

	return verdict(threshold, d)
}

// verdict applies the shared comparison rule: a non-positive threshold is
// "never slow", otherwise the duration must be strictly greater.
func verdict(threshold, d time.Duration) Verdict {
	if threshold <= 0 {
		return Verdict{Slow: false, Threshold: threshold}
	}
	return Verdict{Slow: d > threshold, Threshold: threshold}
}
