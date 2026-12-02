package middleware

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/vibewarden/vibewarden/internal/domain/audit"
	"github.com/vibewarden/vibewarden/internal/domain/waf"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// WAFMode controls the WAF response strategy.
type WAFMode string

const (
	// WAFModeBlock rejects requests that match a WAF rule with 403 Forbidden.
	WAFModeBlock WAFMode = "block"

	// WAFModeDetect logs detections and passes requests through unchanged.
	WAFModeDetect WAFMode = "detect"
)

// WAFConfig holds the complete configuration for WAFMiddleware.
type WAFConfig struct {
	// Mode controls whether detections block or only log. Default: WAFModeDetect.
	Mode WAFMode

	// EnabledCategories maps a waf.Category to a toggle. Categories absent from
	// the map (or mapped to true) are enabled.
	EnabledCategories map[waf.Category]bool

	// ExemptPaths is the list of URL path glob patterns that bypass WAF scanning.
	// The /_vibewarden/* prefix is always exempt.
	ExemptPaths []string

	// BodyScanSkipMediaTypes lists media-type patterns ("application/zip",
	// "image/*") whose request body is never scanned, on any path. Empty means
	// every body is scanned. Query parameters and headers are always scanned.
	BodyScanSkipMediaTypes []string

	// BodyScanSkipPaths lists per-path body-scan exclusions. An entry with no
	// MediaTypes skips the body for any media type on its path.
	BodyScanSkipPaths []waf.BodyScanPathRule
}

// WAFMiddleware returns an HTTP middleware that scans every incoming request
// against the provided RuleSet.
//
// Behaviour:
//   - Paths that match an exempt pattern (including /_vibewarden/*) are passed
//     through without scanning.
//   - Enabled categories are determined by cfg.EnabledCategories; a missing key
//     defaults to enabled.
//   - In WAFModeBlock: the first matching detection produces a 403 Forbidden
//     JSON response (error code "waf_blocked", detail includes rule name).
//   - In WAFModeDetect: all detections are logged and the request passes through.
//   - If auditLogger is non-nil, an audit.AuditEvent is emitted for every
//     detection/block using audit.EventTypeWAFDetection or
//     audit.EventTypeWAFBlocked.
//   - If mc is non-nil, vibewarden_waf_detections_total{rule,mode} is incremented
//     for every detection.
//
// The logger must not be nil; pass slog.Default() if no custom logger is needed.
func WAFMiddleware(
	rs waf.RuleSet,
	cfg WAFConfig,
	logger *slog.Logger,
	mc ports.MetricsCollector,
	auditLogger ports.AuditEventLogger,
) func(http.Handler) http.Handler {
	mode := cfg.Mode
	if mode != WAFModeBlock && mode != WAFModeDetect {
		mode = WAFModeDetect
	}

	matcher, err := NewExemptPathMatcher(cfg.ExemptPaths)
	if err != nil {
		logger.Error("waf middleware: invalid exempt path patterns, falling back to empty list",
			slog.String("error", err.Error()),
		)
		matcher, _ = NewExemptPathMatcher(nil) //nolint:errcheck // nil patterns are always valid
	}

	// Compile the body-scan exclusion policy once. On error, fail closed:
	// the zero policy skips nothing, so every body is scanned. A bad pattern
	// written in vibewarden.yaml never reaches here -- config.Load runs
	// Config.Validate, so vibew serve refuses to start (as do dev, bundle and
	// generate via loadAndResolve). This fallback therefore only covers
	// handler JSON supplied to Caddy directly: vibew eject output, or a
	// hand-edited Caddy config, neither of which goes through config
	// validation.
	bodyScan, err := waf.NewBodyScanPolicy(cfg.BodyScanSkipMediaTypes, cfg.BodyScanSkipPaths)
	if err != nil {
		logger.Error("waf middleware: invalid body_scan configuration, scanning every request body",
			slog.String("error", err.Error()),
		)
		bodyScan = waf.BodyScanPolicy{}
	}
	for _, mt := range bodyScan.AdvisoryMediaTypes() {
		logger.Warn("waf middleware: body scanning disabled for a text-bearing media type",
			slog.String("media_type", mt),
			slog.String("impact", "injection payloads in bodies of this media type will not be detected"),
		)
	}

	modeStr := string(mode)

	// Extract the EventLogDropCounter from mc if it satisfies the interface.
	// OTelAdapter and NoOpMetricsCollector both implement it; other collectors
	// transparently fall back to nil (counter skipped, slog.Warn still fires).
	var drops ports.EventLogDropCounter
	if d, ok := mc.(ports.EventLogDropCounter); ok {
		drops = d
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Bypass exempt paths.
			if matcher.Matches(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			// Body-only exclusion: the request is still scanned, but the
			// body is left untouched when the policy matches.
			skipBody := !bodyScan.IsZero() && bodyScan.SkipBody(r.URL.Path, r.Header.Get("Content-Type"))
			if skipBody {
				logger.Debug("waf: body scan skipped",
					slog.String("path", r.URL.Path),
					slog.String("content_type", r.Header.Get("Content-Type")),
				)
			}

			detections, err := rs.ScanRequestWithOptions(r, waf.ScanOptions{SkipBody: skipBody})
			if err != nil {
				if isReadTimeout(err) {
					// The server's read deadline fired while the body was still
					// arriving: the client stalled. The body is unusable from
					// here on, so forwarding would only fail again upstream.
					logger.Warn("waf middleware: request body stalled, answering 408",
						slog.String("path", r.URL.Path),
						slog.String("error", err.Error()),
					)
					WriteErrorResponse(w, r, http.StatusRequestTimeout, "request_timeout",
						"request body was not received in time")
					return
				}
				// Any other scan failure (unlikely — only body read errors reach
				// here). Fail open: log and pass through.
				logger.Error("waf middleware: scanning request", slog.String("error", err.Error()))
				next.ServeHTTP(w, r)
				return
			}

			for _, d := range detections {
				// Skip categories that the operator has disabled.
				if enabled, ok := cfg.EnabledCategories[d.Rule().Category()]; ok && !enabled {
					continue
				}

				// Increment metric.
				if mc != nil {
					mc.IncWAFDetection(d.Rule().Name(), modeStr)
				}

				if mode == WAFModeBlock {
					// Emit audit event before writing the response.
					emitWAFAuditEvent(r, auditLogger, drops, audit.EventTypeWAFBlocked, d, modeStr)

					logger.Warn("waf: request blocked",
						slog.String("rule", d.Rule().Name()),
						slog.String("category", string(d.Rule().Category())),
						slog.String("severity", string(d.Rule().Severity())),
						slog.String("location", string(d.Location())),
						slog.String("location_key", d.LocationKey()),
						slog.String("path", r.URL.Path),
						slog.String("method", r.Method),
					)

					WriteErrorResponse(w, r, http.StatusForbidden, "waf_blocked",
						fmt.Sprintf("request blocked by WAF rule %q: %s", d.Rule().Name(), wafDetail(d)))
					return
				}

				// Detect mode: log and continue.
				emitWAFAuditEvent(r, auditLogger, drops, audit.EventTypeWAFDetection, d, modeStr)

				logger.Warn("waf: attack detected (detect mode — request allowed)",
					slog.String("rule", d.Rule().Name()),
					slog.String("category", string(d.Rule().Category())),
					slog.String("severity", string(d.Rule().Severity())),
					slog.String("location", string(d.Location())),
					slog.String("location_key", d.LocationKey()),
					slog.String("path", r.URL.Path),
					slog.String("method", r.Method),
				)
			}

			next.ServeHTTP(w, r)
		})
	}
}

// wafDetail returns a short human-readable description of a detection for use
// in the error message and audit details.
func wafDetail(d waf.Detection) string {
	return fmt.Sprintf("matched %s in %s %q",
		d.Rule().Category(), d.Location(), d.LocationKey())
}

// emitWAFAuditEvent records a WAF audit event if auditLogger is non-nil.
// On error it emits slog.Warn and increments the drops counter (if non-nil).
func emitWAFAuditEvent(
	r *http.Request,
	auditLogger ports.AuditEventLogger,
	drops ports.EventLogDropCounter,
	eventType audit.EventType,
	d waf.Detection,
	mode string,
) {
	outcome := audit.OutcomeFailure
	if eventType == audit.EventTypeWAFDetection {
		// In detect mode the request proceeds — outcome is informational.
		outcome = audit.OutcomeSuccess
	}

	ev, err := audit.NewAuditEvent(
		eventType,
		audit.Actor{IP: extractClientIPOrEmpty(r)},
		audit.Target{Path: r.URL.Path},
		outcome,
		CorrelationID(r.Context()),
		map[string]any{
			"method":        r.Method,
			"rule":          d.Rule().Name(),
			"category":      string(d.Rule().Category()),
			"severity":      string(d.Rule().Severity()),
			"location":      string(d.Location()),
			"location_key":  d.LocationKey(),
			"matched_value": d.MatchedValue(),
			"mode":          mode,
		},
	)
	if err != nil {
		return
	}
	logAudit(r.Context(), auditLogger, drops, "waf", ev)
}

// extractClientIPOrEmpty returns the client IP from RemoteAddr, stripping the
// port. Returns an empty string on parse failure. This helper avoids importing
// ExtractClientIP's full proxy-trust logic for the audit actor field, which is
// used for logging only.
func extractClientIPOrEmpty(r *http.Request) string {
	addr := r.RemoteAddr
	if idx := strings.LastIndex(addr, ":"); idx != -1 {
		return addr[:idx]
	}
	return addr
}

// isReadTimeout reports whether a request body read failed because a read
// deadline expired. net/http surfaces this as os.ErrDeadlineExceeded (wrapped
// in a *net.OpError over HTTP/1.1, directly over HTTP/2); the net.Error check
// covers any other transport that only implements Timeout().
func isReadTimeout(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
