package caddy

import (
	"log/slog"
	"sync/atomic"

	"github.com/vibewarden/vibewarden/internal/ports"
)

// RuntimeServices bundles the live service dependencies required by
// VibeWarden's Caddy HTTP handler modules. The composition root
// (cmd/vibewarden) builds these once at startup and publishes them through
// SetRuntimeServices before caddy.Load runs for the first time. Handlers
// retrieve the current set during Provision.
//
// Individual fields may be nil — handlers must check and degrade gracefully
// (log a warning, skip the optional behaviour). This is the same contract
// already honoured by the existing middleware helpers.
type RuntimeServices struct {
	// Logger is the structured logger shared across all handlers.
	Logger *slog.Logger

	// EventLogger is the operational event sink (stdout + OTel + ring buffer
	// in production, an in-memory spy in tests).
	EventLogger ports.EventLogger

	// AuditEventLogger is the security audit sink. When nil, handlers emit a
	// one-time Warn log entry and skip the audit event.
	AuditEventLogger ports.AuditEventLogger

	// RateLimiterFactory creates per-handler rate limiter instances. Required
	// by RateLimitHandler — ProvisionWith returns an error when nil.
	RateLimiterFactory ports.RateLimiterFactory

	// CircuitBreakerFactory creates per-handler circuit breaker instances.
	// Required by CircuitBreakerHandler — ProvisionWith returns an error when nil.
	CircuitBreakerFactory ports.CircuitBreakerFactory

	// UpstreamHealthChecker is the cached upstream background probe. May be nil
	// when the probe is disabled — the health handler renders
	// "upstream":"unknown" in that case and degrades the outer status.
	UpstreamHealthChecker ports.UpstreamHealthChecker

	// SidecarVersion is the running binary version string, used by the health
	// handler to render the "version" field without a separate plumbing path.
	SidecarVersion string

	// SuppressVersion, when true, instructs the health handler to omit the
	// "version" field from the /_vibewarden/health JSON response body.
	// This is the wire-form of health.expose_version: false (OWASP A05
	// hardening). The zero value (false) preserves the pre-existing default
	// of exposing the version, so callers that do not set this field are
	// unaffected.
	SuppressVersion bool

	// AdminLockoutGuard throttles repeated failed admin-token attempts per
	// client IP. It must be a single shared instance: buildAdminAuthHandlerJSON
	// is emitted for the admin route, the config route and the catch-all, so
	// per-handler state would hand an attacker one failure budget per route.
	// When nil, handlers emit a one-time Warn log and admin auth behaves as it
	// did before the lockout existed.
	AdminLockoutGuard ports.AuthLockoutGuard

	// MetricsCollector records counters from inside the Caddy handler chain.
	// It is the single documented route by which a handler reaches the metrics
	// subsystem — Caddy modules are provisioned independently of the plugin
	// registry, so they cannot pull the collector themselves.
	//
	// Nil-safe: handlers must check and skip the metric when it is nil, which
	// is what happens whenever the metrics plugin is disabled.
	MetricsCollector ports.MetricsCollector

	// APIKeyValidator validates API keys presented in the X-API-Key header (or
	// a configured alternative). Required by APIKeyHandler — the handler
	// operates in fail-closed mode when nil (every request gets HTTP 500).
	APIKeyValidator ports.APIKeyValidator
}

// runtimeServicesRegistry is the package-scope atomic pointer. It is written
// only by SetRuntimeServices (the composition root) and read only by
// currentServices (within the caddy adapter package). The zero value of the
// pointer is nil, which currentServices converts to a zero RuntimeServices.
var runtimeServicesRegistry atomic.Pointer[RuntimeServices]

// SetRuntimeServices publishes the services to the atomic registry.
// Safe for concurrent use. Calling this after Provision has run for a handler
// has no effect on already-provisioned handlers; those keep the first set
// (Caddy's handler lifecycle calls Provision exactly once per config load).
func SetRuntimeServices(s RuntimeServices) {
	runtimeServicesRegistry.Store(&s)
}

// currentServices returns the most recently published services, or a
// zero-value RuntimeServices if SetRuntimeServices has never been called.
// Unexported — only the caddy adapter package may read the registry.
func currentServices() RuntimeServices {
	p := runtimeServicesRegistry.Load()
	if p == nil {
		return RuntimeServices{}
	}
	return *p
}
