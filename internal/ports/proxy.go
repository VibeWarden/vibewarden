// Package ports defines the interfaces (ports) for VibeWarden's hexagonal architecture.
package ports

import (
	"context"
	"time"
)

// ProxyServer defines the interface for the reverse proxy server.
// Implementations handle incoming HTTP(S) requests and forward them to upstream.
type ProxyServer interface {
	// Start begins listening for incoming requests.
	// Blocks until the context is cancelled or an error occurs.
	Start(ctx context.Context) error

	// Stop gracefully shuts down the proxy server.
	// The provided context controls the shutdown timeout.
	Stop(ctx context.Context) error

	// Reload applies configuration changes without dropping connections.
	// Not all implementations may support reload; they should return an error if not.
	Reload(ctx context.Context) error
}

// ServerTimeoutsConfig holds HTTP server-level timeout settings.
// These are applied to the Caddy HTTP server and bound the total time for each
// phase of an HTTP connection, independent of the upstream resilience timeout
// (which only covers the time waiting for the upstream to respond).
type ServerTimeoutsConfig struct {
	// ReadTimeout is the maximum duration for reading the entire incoming request,
	// including the body. Zero or TimeoutDisabled means no timeout.
	// Default: 30s.
	ReadTimeout time.Duration

	// WriteTimeout is the maximum duration before timing out writes of the
	// response. Zero or TimeoutDisabled means no timeout.
	// Default: 60s.
	WriteTimeout time.Duration

	// IdleTimeout is the maximum amount of time to wait for the next request
	// when keep-alives are enabled. Zero leaves the proxy's default (5m);
	// TimeoutDisabled turns it off.
	// Default: 120s.
	IdleTimeout time.Duration

	// ReadHeaderTimeout bounds reading the request headers. Zero leaves the
	// proxy's default (1m); TimeoutDisabled turns it off.
	ReadHeaderTimeout time.Duration

	// ReadIdleTimeout aborts a request body read that makes no progress for
	// this long. It does not bound a slow but steady upload. Zero leaves the
	// proxy's default (1m); TimeoutDisabled turns it off.
	ReadIdleTimeout time.Duration

	// WriteIdleTimeout aborts a response write that makes no progress for this
	// long, for example because the client stopped reading. A pause between
	// writes (a quiet SSE stream) does not count. Zero leaves the proxy's
	// default (1m); TimeoutDisabled turns it off.
	WriteIdleTimeout time.Duration
}

// TimeoutDisabled is the ServerTimeoutsConfig value for a timeout the operator
// turned off explicitly ("0" in vibewarden.yaml). It is distinct from the zero
// value, which leaves the proxy's own default in place for the timeouts that
// have one.
const TimeoutDisabled time.Duration = -1

// ProxyConfig holds configuration for the proxy server.
// This is a domain-agnostic configuration that ports can depend on.
type ProxyConfig struct {
	// ListenAddr is the address to bind to (e.g., "127.0.0.1:8080")
	ListenAddr string

	// UpstreamAddr is the address of the upstream application (e.g., "127.0.0.1:3000")
	UpstreamAddr string

	// Version is the binary version string, used in health check responses.
	Version string

	// ServerTimeouts holds HTTP server-level connection timeouts.
	ServerTimeouts ServerTimeoutsConfig

	// MaxConnections caps the number of concurrent inbound connections the
	// server accepts on each of its listeners. When the cap is reached,
	// further connections are accepted and immediately closed (refused)
	// until an existing connection ends; established connections and
	// in-flight requests are unaffected.
	// A value of 0 disables the cap. Negative values are rejected by config
	// validation and treated as 0 here.
	MaxConnections int

	// MaxHeaderBytes caps the size of a request's header block in bytes. Zero
	// or less leaves the proxy's default (16 KiB).
	MaxHeaderBytes int

	// TLS configuration
	TLS TLSConfig

	// SecurityHeaders configuration
	SecurityHeaders SecurityHeadersConfig

	// Auth configuration — controls Kratos session validation and flow proxying.
	Auth AuthConfig

	// RateLimit configuration — controls per-IP and per-user rate limiting.
	RateLimit RateLimitConfig

	// Metrics configuration — controls the Prometheus metrics endpoint.
	Metrics MetricsProxyConfig

	// AdminAuth configuration — controls bearer-token protection of
	// /_vibewarden/admin/* endpoints.
	AdminAuth AdminAuthConfig

	// Admin configuration — controls the admin HTTP API server that serves
	// /_vibewarden/admin/* routes via an internal reverse proxy.
	Admin AdminProxyConfig

	// BodySize configuration — controls request body size limiting.
	BodySize BodySizeConfig

	// SlowRequest configuration — controls threshold-gated slow-request
	// detection for inbound requests.
	SlowRequest SlowRequestConfig

	// IPFilter configuration — controls IP-based access control.
	IPFilter IPFilterConfig

	// Resilience configuration — controls upstream timeout and similar
	// protective features.
	Resilience ResilienceConfig

	// Readiness configuration — controls the /_vibewarden/ready endpoint that
	// reports whether all plugins are initialised and the upstream is reachable.
	Readiness ReadinessProxyConfig

	// Compression configuration — controls response body compression.
	Compression CompressionConfig

	// ResponseHeaders configuration — controls arbitrary response header
	// modifications applied after all other middleware (including security headers).
	ResponseHeaders ResponseHeadersConfig

	// ExtraRoutes holds additional named routes contributed by plugins via
	// CaddyContributor.ContributeCaddyRoutes. Routes are inserted before the
	// catch-all proxy route, ordered by ascending Priority.
	ExtraRoutes []CaddyRoute

	// ExtraHandlers holds additional handlers contributed by plugins via
	// CaddyContributor.ContributeCaddyHandlers. Handlers are inserted into the
	// catch-all route's handler chain, ordered by ascending Priority.
	ExtraHandlers []CaddyHandler

	// SkipStartEvent, when true, instructs the proxy adapter not to emit the
	// proxy.started structured event on Start(). This escape hatch exists for
	// callers that wish to emit start events themselves.
	SkipStartEvent bool
}

// ResponseHeadersConfig holds configuration for arbitrary response header modifications.
// Operations are applied in the order: remove, then set, then add.
// This handler runs on the catch-all app-proxied route only, after the global
// security-headers route, so it can override or extend any header set there —
// but only for app responses, not for VibeWarden's own routes (#1540).
type ResponseHeadersConfig struct {
	// Enabled toggles response header modification.
	Enabled bool

	// Set maps header names to values that overwrite the existing header value,
	// or create the header if it is not already present.
	// Values may reference environment variables using the ${VAR} syntax, which
	// Caddy evaluates at request time via its placeholder mechanism.
	Set map[string]string

	// Add maps header names to values that are appended to the existing header
	// value, or created when the header is not already present.
	// Values may reference environment variables using the ${VAR} syntax.
	Add map[string]string

	// Remove is the list of header names to delete from every response.
	Remove []string
}

// CompressionConfig holds configuration for response body compression.
// Caddy's native encode handler is used to perform the compression, so no
// additional dependencies are required.
type CompressionConfig struct {
	// Enabled toggles response compression. Defaults to true.
	Enabled bool

	// Algorithms is the ordered list of compression algorithms to offer.
	// Caddy negotiates the best algorithm with the client via Accept-Encoding.
	// Valid values: "gzip", "zstd".
	// Defaults to ["zstd", "gzip"] when empty.
	Algorithms []string
}

// ReadinessProxyConfig holds configuration for exposing the readiness probe
// endpoint through the Caddy reverse proxy.
type ReadinessProxyConfig struct {
	// Enabled toggles the readiness endpoint at /_vibewarden/ready.
	Enabled bool

	// InternalAddr is the host:port of the internal HTTP server that serves
	// the readiness handler (e.g. "127.0.0.1:9093"). Caddy reverse-proxies
	// /_vibewarden/ready to this address.
	// This field must be set when Enabled is true.
	InternalAddr string
}

// ResilienceConfig holds configuration for upstream resilience features.
type ResilienceConfig struct {
	// Timeout is the maximum duration to wait for the upstream application to
	// respond before returning 504 Gateway Timeout.
	// A zero value disables the timeout (no limit).
	Timeout time.Duration

	// CircuitBreaker holds configuration for the circuit breaker middleware.
	CircuitBreaker CircuitBreakerConfig

	// Retry holds configuration for the retry-with-backoff middleware.
	Retry RetryConfig
}

// RetryConfig holds configuration for the retry-with-exponential-backoff middleware.
type RetryConfig struct {
	// Enabled toggles the retry middleware.
	Enabled bool

	// MaxAttempts is the total number of attempts (including the initial request).
	// Must be >= 2 when Enabled is true. Defaults to 3.
	MaxAttempts int

	// InitialBackoff is the wait duration before the first retry.
	// Subsequent retries double the previous wait (capped at MaxBackoff). Defaults to 100ms.
	InitialBackoff time.Duration

	// MaxBackoff is the upper bound on the backoff duration. Defaults to 10s.
	MaxBackoff time.Duration

	// RetryOn is the set of HTTP status codes that should trigger a retry.
	// Defaults to [502, 503, 504].
	RetryOn []int
}

// IPFilterConfig holds configuration for IP-based access control.
type IPFilterConfig struct {
	// Enabled toggles IP filtering.
	Enabled bool

	// Mode selects the filter behaviour: "allowlist" or "blocklist".
	Mode string

	// Addresses is the list of IP addresses or CIDR ranges to evaluate.
	Addresses []string

	// TrustProxyHeaders, when true, reads X-Forwarded-For for the real client IP.
	TrustProxyHeaders bool
}

// BodySizeConfig holds configuration for the request body size limiting middleware.
type BodySizeConfig struct {
	// Enabled toggles body size limiting.
	Enabled bool

	// MaxBytes is the global default maximum request body size in bytes.
	// Requests with a larger body receive 413 Payload Too Large.
	// A value of 0 means no limit.
	MaxBytes int64

	// Overrides defines per-path body size limits that take precedence over MaxBytes.
	Overrides []BodySizeOverride
}

// BodySizeOverride defines a path-specific body size limit.
type BodySizeOverride struct {
	// Path is the URL path prefix to match (e.g. "/api/upload").
	Path string

	// MaxBytes is the maximum request body size for this path in bytes.
	// A value of 0 means no limit for this path.
	MaxBytes int64
}

// SlowRequestConfig holds configuration for threshold-gated slow-request
// detection. It is the ports-level form of telemetry.slow_request: the single
// YAML overrides list is split into two typed slices here, so no consumer has
// to re-inspect which of path/route an entry carried.
type SlowRequestConfig struct {
	// Enabled toggles slow-request detection.
	Enabled bool

	// Threshold is the global latency above which a request is reported slow.
	// A value of 0 or less disables detection for everything that does not
	// match an override.
	Threshold time.Duration

	// PathOverrides defines per-path inbound thresholds that take precedence
	// over Threshold. The longest matching path prefix wins.
	PathOverrides []SlowRequestPathOverride

	// RouteOverrides defines per-route egress thresholds that take precedence
	// over Threshold. The route name is matched exactly.
	RouteOverrides []SlowRequestRouteOverride
}

// SlowRequestPathOverride defines a path-specific slow-request threshold for
// inbound requests.
type SlowRequestPathOverride struct {
	// Path is the URL path prefix to match (e.g. "/api/export").
	Path string

	// Threshold is the latency above which a matching request is slow.
	Threshold time.Duration
}

// SlowRequestRouteOverride defines a route-specific slow-request threshold for
// egress calls.
type SlowRequestRouteOverride struct {
	// Route is the egress route name to match exactly (e.g. "openai").
	Route string

	// Threshold is the latency above which a call on Route is slow.
	Threshold time.Duration
}

// AdminProxyConfig holds configuration for exposing the admin API through
// the Caddy reverse proxy.
type AdminProxyConfig struct {
	// Enabled toggles the admin API routes at /_vibewarden/admin/*.
	Enabled bool

	// InternalAddr is the host:port of the internal HTTP server that serves
	// the admin API handlers (e.g., "127.0.0.1:9092"). Caddy reverse-proxies
	// /_vibewarden/admin/* to this address.
	// This field must be set when Enabled is true.
	InternalAddr string
}

// MetricsProxyConfig holds configuration for exposing the Prometheus metrics
// endpoint through the Caddy reverse proxy.
type MetricsProxyConfig struct {
	// Enabled toggles the metrics endpoint at /_vibewarden/metrics.
	Enabled bool

	// InternalAddr is the host:port of the internal HTTP server that serves the
	// Prometheus handler (e.g., "127.0.0.1:9091"). Caddy reverse-proxies
	// /_vibewarden/metrics to this address.
	// This field must be set when Enabled is true.
	InternalAddr string
}

// TLSProvider identifies how TLS certificates are provisioned.
// Use the TLSProvider* constants for valid values.
type TLSProvider string

const (
	// TLSProviderLetsEncrypt provisions certificates automatically via ACME (Let's Encrypt).
	// When used without acme_ca override, a fallback chain of LE -> ZeroSSL -> Buypass
	// is configured for automatic failover.
	TLSProviderLetsEncrypt TLSProvider = "letsencrypt"

	// TLSProviderZeroSSL provisions certificates via ZeroSSL's ACME endpoint.
	// Requires tls.email for automatic EAB registration.
	TLSProviderZeroSSL TLSProvider = "zerossl"

	// TLSProviderBuypass provisions certificates via Buypass Go SSL's ACME endpoint.
	TLSProviderBuypass TLSProvider = "buypass"

	// TLSProviderLetsEncryptStaging provisions certificates via Let's Encrypt's
	// staging environment. Useful for testing without hitting production rate limits.
	TLSProviderLetsEncryptStaging TLSProvider = "letsencrypt-staging"

	// TLSProviderSelfSigned instructs Caddy to generate a self-signed certificate.
	// Intended for local development and testing only.
	TLSProviderSelfSigned TLSProvider = "self-signed"

	// TLSProviderExternal means the operator supplies the certificate and key files.
	// Use CertPath and KeyPath to specify the file paths.
	TLSProviderExternal TLSProvider = "external"
)

// TLSCertMonitoringConfig holds configuration for the certificate expiry monitor.
type TLSCertMonitoringConfig struct {
	// Enabled toggles the certificate expiry monitor.
	// Defaults to true when TLS is enabled.
	Enabled bool

	// CheckInterval is how often the monitor reads the certificate and checks
	// expiry. Defaults to 6 hours.
	CheckInterval time.Duration

	// WarningThreshold is the time-before-expiry at which a
	// tls.cert_expiry_warning event is emitted. Defaults to 30 days.
	WarningThreshold time.Duration

	// CriticalThreshold is the time-before-expiry at which a
	// tls.cert_expiry_critical event is emitted and the health check reports
	// degraded. Defaults to 7 days.
	CriticalThreshold time.Duration
}

// TLSConfig holds TLS-specific settings.
type TLSConfig struct {
	// Enabled toggles TLS termination.
	Enabled bool

	// Provider selects how certificates are provisioned.
	// Valid values: "letsencrypt", "self-signed", "external".
	// Defaults to "self-signed" when empty and Enabled is true.
	Provider TLSProvider

	// Domain is the hostname for certificate provisioning.
	// Required when Provider is TLSProviderLetsEncrypt.
	Domain string

	// CertPath is the path to a PEM-encoded certificate file.
	// Required when Provider is TLSProviderExternal.
	CertPath string

	// KeyPath is the path to a PEM-encoded private key file.
	// Required when Provider is TLSProviderExternal.
	KeyPath string

	// StoragePath is where Caddy stores ACME certificates on disk.
	// Uses the Caddy default when empty (applicable to TLSProviderLetsEncrypt only).
	StoragePath string

	// Email is the ACME account email address used for certificate notifications
	// and, for some CAs (e.g. ZeroSSL), automatic EAB registration.
	// Optional for Let's Encrypt; required for ZeroSSL.
	Email string

	// ACMECA is the ACME directory URL to use instead of the default
	// (Let's Encrypt production). Only applicable when Provider is
	// TLSProviderLetsEncrypt.
	// Example: "https://acme-staging-v02.api.letsencrypt.org/directory"
	ACMECA string

	// CertMonitoring holds configuration for the background certificate
	// expiry monitor. The monitor is only active when TLS is enabled.
	CertMonitoring TLSCertMonitoringConfig
}

// SecurityHeadersConfig holds security header settings.
type SecurityHeadersConfig struct {
	// Enabled toggles security headers middleware
	Enabled bool

	// HSTSMaxAge is the max-age in seconds (default: 31536000 = 1 year)
	HSTSMaxAge int
	// HSTSIncludeSubDomains includes the includeSubDomains directive
	HSTSIncludeSubDomains bool
	// HSTSPreload includes the preload directive
	HSTSPreload bool

	// ContentTypeNosniff sets X-Content-Type-Options: nosniff
	ContentTypeNosniff bool

	// FrameOption sets X-Frame-Options value: "DENY", "SAMEORIGIN", or "" (disabled)
	FrameOption string

	// ContentSecurityPolicy sets the Content-Security-Policy value (empty = disabled)
	ContentSecurityPolicy string

	// ReferrerPolicy sets the Referrer-Policy value (empty = disabled)
	ReferrerPolicy string

	// PermissionsPolicy sets the Permissions-Policy value (empty = disabled)
	PermissionsPolicy string

	// CrossOriginOpenerPolicy sets the Cross-Origin-Opener-Policy value.
	// Recommended: "same-origin". Empty string disables the header.
	CrossOriginOpenerPolicy string

	// CrossOriginResourcePolicy sets the Cross-Origin-Resource-Policy value.
	// Recommended: "same-origin". Empty string disables the header.
	CrossOriginResourcePolicy string

	// PermittedCrossDomainPolicies sets the X-Permitted-Cross-Domain-Policies value.
	// Recommended: "none". Empty string disables the header.
	PermittedCrossDomainPolicies string

	// SuppressViaHeader, when true, removes the Via header that Caddy's
	// reverse proxy adds to forwarded responses. Suppressing this header
	// reduces information disclosure about the proxy infrastructure.
	SuppressViaHeader bool
}
