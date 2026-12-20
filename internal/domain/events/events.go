// Package events defines domain events for the VibeWarden structured log schema.
// This package has zero external dependencies — only Go stdlib (time, fmt).
//
// Every security-relevant action in VibeWarden emits one of these typed events.
// Consumers write events via the ports.EventLogger interface; the domain layer
// never performs I/O directly.
package events

import "time"

// SchemaVersion is the current version of the event schema.
// Changing this is a breaking change and must be documented in the schema
// changelog before being deployed.
const SchemaVersion = "v1"

// Event type constants identify the kind of event being emitted.
// These values are stable and form part of the public schema contract.
const (
	// EventTypeProxyStarted is emitted once when the reverse proxy starts
	// successfully and is ready to accept connections.
	EventTypeProxyStarted = "proxy.started"

	// EventTypeProxyKratosFlow is emitted for every request routed to the
	// Ory Kratos self-service flow API.
	EventTypeProxyKratosFlow = "proxy.kratos_flow"

	// EventTypeAuthSuccess is emitted when a request carries a valid session
	// and is allowed to proceed to the upstream application.
	EventTypeAuthSuccess = "auth.success"

	// EventTypeAuthFailed is emitted when a request is rejected due to a
	// missing, invalid, or expired session.
	EventTypeAuthFailed = "auth.failed"

	// EventTypeRateLimitHit is emitted when a request is rejected because the
	// caller has exceeded their per-IP or per-user rate limit.
	EventTypeRateLimitHit = "rate_limit.hit"

	// EventTypeRateLimitUnidentified is emitted when a request is rejected
	// because the client IP address could not be determined.
	EventTypeRateLimitUnidentified = "rate_limit.unidentified_client"

	// EventTypeRequestBlocked is emitted when a request is blocked by a
	// middleware layer for a reason other than auth or rate limiting (e.g. a
	// security policy violation).
	EventTypeRequestBlocked = "request.blocked"

	// EventTypeRequestSlow is emitted when a request takes longer than the
	// configured telemetry.slow_request threshold. It covers both inbound
	// requests proxied to the wrapped application and outbound calls made
	// through the egress proxy; the payload's scope field distinguishes them.
	EventTypeRequestSlow = "request.slow"

	// EventTypeTLSCertificateIssued is emitted when a new TLS certificate is
	// successfully obtained or renewed.
	EventTypeTLSCertificateIssued = "tls.certificate_issued"

	// EventTypeTLSACMEChainSkipped is emitted once at TLS plugin Init for every
	// issuer that was evaluated for the default ACME fallback chain but excluded
	// (e.g. ZeroSSL skipped because tls.email is empty).
	EventTypeTLSACMEChainSkipped = "tls.acme.chain_skipped"

	// EventTypeTLSACMEChainFallback is emitted whenever Caddy transitions
	// between issuers in an active fallback chain. Emitted only when the
	// underlying Caddy/certmagic/acmez library exposes a stable hook for
	// runtime issuer transitions. See ADR-083 for the reserved schema.
	EventTypeTLSACMEChainFallback = "tls.acme.chain_fallback"

	// EventTypeTLSACMEChainConfigured is emitted once per TLS plugin Init with
	// the resolved ACME issuer chain. Always emitted for ACME providers, so
	// operators and log aggregators can see what was actually wired up.
	EventTypeTLSACMEChainConfigured = "tls.acme.chain_configured"

	// EventTypeTLSACMEProviderDeprecated is emitted at TLS plugin Init when
	// the operator explicitly selects a deprecated ACME provider (currently
	// "buypass", whose directory returns 403 Forbidden per #1055).
	EventTypeTLSACMEProviderDeprecated = "tls.acme.provider_deprecated"

	// EventTypeUserCreated is emitted when a new user identity is created in
	// the identity provider.
	EventTypeUserCreated = "user.created"

	// EventTypeUserDeleted is emitted when a user identity is deleted from the
	// identity provider.
	EventTypeUserDeleted = "user.deleted"

	// EventTypeUserDeactivated is emitted when a user identity is deactivated,
	// preventing further authentication while retaining the identity record.
	EventTypeUserDeactivated = "user.deactivated"

	// EventTypeAuthProviderUnavailable is emitted when the auth provider
	// (Ory Kratos) becomes unreachable and requests are being affected.
	EventTypeAuthProviderUnavailable = "auth.provider_unavailable"

	// EventTypeAuthProviderRecovered is emitted when the auth provider
	// (Ory Kratos) becomes reachable again after a period of unavailability.
	EventTypeAuthProviderRecovered = "auth.provider_recovered"

	// EventTypeAuditLogFailure is emitted when an audit log entry cannot be
	// persisted to the backing store (e.g. PostgreSQL is unavailable).
	// The operation that triggered the audit entry is not rolled back.
	EventTypeAuditLogFailure = "audit.log_failure"

	// EventTypeIPFilterBlocked is emitted when a request is rejected by the
	// IP filter plugin because the client IP is not in the allowlist or is
	// in the blocklist.
	EventTypeIPFilterBlocked = "ip_filter.blocked"

	// EventTypeSecretRotated is emitted when a dynamic secret (e.g. dynamic
	// Postgres credentials) is successfully rotated before its TTL expires.
	EventTypeSecretRotated = "secret.rotated"

	// EventTypeSecretRotationFailed is emitted when a dynamic secret rotation
	// attempt fails. The old credentials remain in use until the next retry.
	EventTypeSecretRotationFailed = "secret.rotation_failed"

	// EventTypeSecretHealthCheck is emitted on each scheduled secret health
	// check run. The payload contains the list of findings (if any).
	EventTypeSecretHealthCheck = "secret.health_check"

	// EventTypeRateLimitStoreFallback is emitted when the Redis rate limit
	// store becomes unavailable and the rate limiter falls back to the
	// in-memory store to preserve availability.
	EventTypeRateLimitStoreFallback = "rate_limit.store_fallback"

	// EventTypeRateLimitStoreRecovered is emitted when the Redis rate limit
	// store becomes reachable again after a period of unavailability and the
	// rate limiter switches back from the in-memory fallback.
	EventTypeRateLimitStoreRecovered = "rate_limit.store_recovered"

	// EventTypeUpstreamTimeout is emitted when the upstream application does
	// not respond within the configured resilience.timeout duration. The
	// request is terminated and a 504 Gateway Timeout is returned to the
	// client.
	EventTypeUpstreamTimeout = "upstream.timeout"

	// EventTypeUpstreamRetry is emitted each time the retry middleware retries
	// a failed upstream request. One event is emitted per retry attempt; the
	// initial request does not produce a retry event.
	EventTypeUpstreamRetry = "upstream.retry"

	// EventTypeAPIKeySuccess is emitted when a request is authenticated
	// successfully via an API key.
	EventTypeAPIKeySuccess = "auth.api_key.success"

	// EventTypeAPIKeyFailed is emitted when a request is rejected because the
	// presented API key is missing, invalid, or belongs to an inactive key.
	EventTypeAPIKeyFailed = "auth.api_key.failed"

	// EventTypeAPIKeyForbidden is emitted when a valid API key is presented but
	// lacks the required scopes to access the requested path+method combination.
	EventTypeAPIKeyForbidden = "auth.api_key.forbidden"

	// EventTypeMaintenanceRequestBlocked is emitted when a request is rejected
	// because maintenance mode is enabled. The path and method of the blocked
	// request are included in the payload.
	EventTypeMaintenanceRequestBlocked = "maintenance.request_blocked"

	// EventTypeTLSCertExpiryWarning is emitted by the certificate expiry monitor
	// when a TLS certificate expires within 30 days. The payload includes the
	// certificate subject, issuer, expiry time, and days remaining.
	EventTypeTLSCertExpiryWarning = "tls.cert_expiry_warning"

	// EventTypeTLSCertExpiryCritical is emitted by the certificate expiry monitor
	// when a TLS certificate expires within 7 days. The payload includes the
	// certificate subject, issuer, expiry time, and days remaining.
	EventTypeTLSCertExpiryCritical = "tls.cert_expiry_critical"

	// EventTypeConfigReloaded is emitted when configuration is successfully
	// reloaded from disk and applied to all components.
	EventTypeConfigReloaded = "config.reloaded"

	// EventTypeConfigReloadFailed is emitted when configuration reload fails
	// due to validation errors or other issues. The old config remains active.
	EventTypeConfigReloadFailed = "config.reload_failed"

	// EventTypeWebhookSignatureValid is emitted when an inbound webhook request
	// carries a valid signature that matches the configured secret.
	EventTypeWebhookSignatureValid = "webhook.signature_valid"

	// EventTypeWebhookSignatureInvalid is emitted when an inbound webhook request
	// carries an invalid or missing signature. The request is rejected with 401.
	EventTypeWebhookSignatureInvalid = "webhook.signature_invalid"
)

// Event is the base structured log event.
// All VibeWarden log events follow this schema for AI-readability.
// The schema is published at vibewarden.dev/schema/v1/event.json.
type Event struct {
	// SchemaVersion identifies the schema version (always "v1" for now).
	SchemaVersion string

	// EventType identifies the event kind (e.g., "auth.success", "rate_limit.hit").
	EventType string

	// Timestamp is when the event occurred, always in UTC.
	Timestamp time.Time

	// AISummary is a human- and AI-readable sentence describing what happened.
	// It should be concise (under 200 characters) and include the most relevant
	// identifiers so an LLM can understand the event without reading the payload.
	AISummary string

	// Severity is the severity level for agent triage (info, low, medium, high, critical).
	Severity Severity

	// Category groups the event for filtering (auth, network, policy, resilience, secret, user, audit).
	Category Category

	// Payload contains event-specific structured data.
	// Keys and value types are defined per event type in the JSON schema.
	Payload map[string]any

	// Actor identifies the entity that initiated the action (e.g. a client IP,
	// an authenticated user, or the internal system). Zero value means unknown.
	Actor Actor

	// Resource describes the target of the action (e.g. an HTTP endpoint, an
	// egress route, the configuration file). Zero value means unknown.
	Resource Resource

	// Outcome is the enforcement result: allowed, blocked, rate_limited, or
	// failed. Empty string means the event is informational (no decision taken).
	Outcome Outcome

	// RiskSignals is the list of machine-detectable risk indicators associated
	// with this event. Nil or empty means no risk signals were detected.
	RiskSignals []RiskSignal

	// RequestID is the inbound request identifier propagated from the client
	// (e.g. the X-Request-ID header value). Empty when not present.
	RequestID string

	// TraceID is the W3C trace-id of the active OpenTelemetry span at the time
	// the event was emitted. Empty when no tracing context is available.
	TraceID string

	// TriggeredBy is the internal component or subsystem that raised this event
	// (e.g. "auth_middleware", "rate_limit_middleware", "egress_proxy").
	// Empty when the source is implicit from the EventType.
	TriggeredBy string
}
