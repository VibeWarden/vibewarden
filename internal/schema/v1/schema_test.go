// Package v1_test validates that domain event constructors produce JSON that
// conforms to the VibeWarden v1 event schema contract.
//
// Rather than pulling in a JSON Schema validator library, this test encodes the
// schema rules directly: it marshals each event to JSON, unmarshals it into a
// generic map, and then asserts that every required field is present with the
// correct type and value. This keeps the test portable and adds zero external
// dependencies to the project.
package v1_test

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/domain/events"
)

// eventTypePattern is the compiled JSON Schema pattern for the event_type field.
// It encodes the pattern constraint defined in schema/v1/event.json. If the
// canonical schema pattern is updated the regexp here must be updated in
// lockstep. The canonical source of truth is schema/v1/event.json; this
// hand-encoded version exists so that the test has zero I/O dependencies.
var eventTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// eventTypeMatchesSchemaPattern reports whether s satisfies the event_type
// pattern constraint defined in the v1 JSON Schema.
func eventTypeMatchesSchemaPattern(s string) bool {
	return eventTypePattern.MatchString(s)
}

// jsonEvent is the wire representation of an Event as emitted by the slog
// adapter. We reproduce the field mapping here so the test is independent of
// the adapter package.
type jsonEvent struct {
	SchemaVersion string         `json:"schema_version"`
	EventType     string         `json:"event_type"`
	Timestamp     time.Time      `json:"timestamp"`
	AISummary     string         `json:"ai_summary"`
	Payload       map[string]any `json:"payload"`
}

// marshalEvent serialises a domain Event into the JSON wire format used by the
// slog adapter, then deserialises it back so the test can inspect field values.
func marshalEvent(t *testing.T, e events.Event) jsonEvent {
	t.Helper()

	wire := map[string]any{
		"schema_version": e.SchemaVersion,
		"event_type":     e.EventType,
		"timestamp":      e.Timestamp.Format(time.RFC3339),
		"ai_summary":     e.AISummary,
		"payload":        e.Payload,
	}

	b, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}

	var out jsonEvent
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	return out
}

// assertBaseFields verifies the invariants that every v1 event must satisfy.
func assertBaseFields(t *testing.T, je jsonEvent, wantEventType string) {
	t.Helper()

	if je.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want %q", je.SchemaVersion, "v1")
	}
	if je.EventType != wantEventType {
		t.Errorf("event_type = %q, want %q", je.EventType, wantEventType)
	}
	if je.Timestamp.IsZero() {
		t.Error("timestamp is zero")
	}
	if je.AISummary == "" {
		t.Error("ai_summary is empty")
	}
	const maxSummary = 200
	if len(je.AISummary) > maxSummary {
		t.Errorf("ai_summary length = %d, exceeds maximum %d", len(je.AISummary), maxSummary)
	}
	if je.Payload == nil {
		t.Error("payload is nil")
	}
}

// requireString asserts that payload[key] exists and equals want.
func requireString(t *testing.T, payload map[string]any, key, want string) {
	t.Helper()
	v, ok := payload[key]
	if !ok {
		t.Errorf("payload missing required key %q", key)
		return
	}
	got, ok := v.(string)
	if !ok {
		t.Errorf("payload[%q] type = %T, want string", key, v)
		return
	}
	if got != want {
		t.Errorf("payload[%q] = %q, want %q", key, got, want)
	}
}

// requireBool asserts that payload[key] exists and equals want.
func requireBool(t *testing.T, payload map[string]any, key string, want bool) {
	t.Helper()
	v, ok := payload[key]
	if !ok {
		t.Errorf("payload missing required key %q", key)
		return
	}
	got, ok := v.(bool)
	if !ok {
		t.Errorf("payload[%q] type = %T, want bool", key, v)
		return
	}
	if got != want {
		t.Errorf("payload[%q] = %v, want %v", key, got, want)
	}
}

// requireNumber asserts that payload[key] exists (JSON numbers unmarshal to
// float64 in Go's encoding/json).
func requireNumber(t *testing.T, payload map[string]any, key string) {
	t.Helper()
	v, ok := payload[key]
	if !ok {
		t.Errorf("payload missing required key %q", key)
		return
	}
	if _, ok := v.(float64); !ok {
		t.Errorf("payload[%q] type = %T, want float64 (JSON number)", key, v)
	}
}

// requireAbsent asserts that payload does not contain key.
func requireAbsent(t *testing.T, payload map[string]any, key string) {
	t.Helper()
	if _, ok := payload[key]; ok {
		t.Errorf("payload contains unexpected key %q", key)
	}
}

// --- proxy.started ---

func TestSchemaProxyStarted(t *testing.T) {
	tests := []struct {
		name   string
		params events.ProxyStartedParams
	}{
		{
			name: "tls enabled with letsencrypt",
			params: events.ProxyStartedParams{
				ListenAddr:             ":8443",
				UpstreamAddr:           "localhost:3000",
				TLSEnabled:             true,
				TLSProvider:            "letsencrypt",
				SecurityHeadersEnabled: true,
				Version:                "1.2.3",
			},
		},
		{
			name: "tls disabled",
			params: events.ProxyStartedParams{
				ListenAddr:             ":8080",
				UpstreamAddr:           "localhost:4000",
				TLSEnabled:             false,
				TLSProvider:            "",
				SecurityHeadersEnabled: false,
				Version:                "0.0.1",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewProxyStarted(tt.params))

			assertBaseFields(t, je, "proxy.started")
			requireString(t, je.Payload, "listen", tt.params.ListenAddr)
			requireString(t, je.Payload, "upstream", tt.params.UpstreamAddr)
			requireBool(t, je.Payload, "tls_enabled", tt.params.TLSEnabled)
			requireString(t, je.Payload, "tls_provider", tt.params.TLSProvider)
			requireBool(t, je.Payload, "security_headers_enabled", tt.params.SecurityHeadersEnabled)
			requireString(t, je.Payload, "version", tt.params.Version)
		})
	}
}

// --- proxy.kratos_flow ---

func TestSchemaProxyKratosFlow(t *testing.T) {
	tests := []struct {
		name   string
		params events.ProxyKratosFlowParams
	}{
		{
			name:   "browser login flow",
			params: events.ProxyKratosFlowParams{Method: "GET", Path: "/self-service/login/browser"},
		},
		{
			name:   "registration API POST",
			params: events.ProxyKratosFlowParams{Method: "POST", Path: "/.ory/kratos/public/self-service/registration"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewProxyKratosFlow(tt.params))

			assertBaseFields(t, je, "proxy.kratos_flow")
			requireString(t, je.Payload, "method", tt.params.Method)
			requireString(t, je.Payload, "path", tt.params.Path)
		})
	}
}

// --- auth.success ---

func TestSchemaAuthSuccess(t *testing.T) {
	tests := []struct {
		name   string
		params events.AuthSuccessParams
	}{
		{
			name: "standard authenticated GET",
			params: events.AuthSuccessParams{
				Method:     "GET",
				Path:       "/api/data",
				SessionID:  "sess-abc123",
				IdentityID: "id-xyz456",
				Email:      "alice@example.com",
			},
		},
		{
			name: "POST to admin endpoint",
			params: events.AuthSuccessParams{
				Method:     "POST",
				Path:       "/admin/users",
				SessionID:  "sess-def789",
				IdentityID: "id-admin001",
				Email:      "admin@example.com",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewAuthSuccess(tt.params))

			assertBaseFields(t, je, "auth.success")
			requireString(t, je.Payload, "method", tt.params.Method)
			requireString(t, je.Payload, "path", tt.params.Path)
			requireString(t, je.Payload, "session_id", tt.params.SessionID)
			requireString(t, je.Payload, "identity_id", tt.params.IdentityID)
			requireString(t, je.Payload, "email", tt.params.Email)
		})
	}
}

// --- auth.failed ---

func TestSchemaAuthFailed(t *testing.T) {
	tests := []struct {
		name   string
		params events.AuthFailedParams
	}{
		{
			name: "missing session cookie",
			params: events.AuthFailedParams{
				Method: "GET",
				Path:   "/dashboard",
				Reason: "missing session cookie",
				Detail: "",
			},
		},
		{
			name: "provider unavailable with detail",
			params: events.AuthFailedParams{
				Method: "POST",
				Path:   "/api/submit",
				Reason: "auth provider unavailable",
				Detail: "connection refused",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewAuthFailed(tt.params))

			assertBaseFields(t, je, "auth.failed")
			requireString(t, je.Payload, "method", tt.params.Method)
			requireString(t, je.Payload, "path", tt.params.Path)
			requireString(t, je.Payload, "reason", tt.params.Reason)
			requireString(t, je.Payload, "detail", tt.params.Detail)
		})
	}
}

// --- rate_limit.hit ---

func TestSchemaRateLimitHit(t *testing.T) {
	tests := []struct {
		name            string
		params          events.RateLimitHitParams
		wantClientIPKey bool
	}{
		{
			name: "IP limit exceeded",
			params: events.RateLimitHitParams{
				LimitType:         "ip",
				Identifier:        "192.168.1.1",
				RequestsPerSecond: 10,
				Burst:             20,
				RetryAfterSeconds: 3,
				Path:              "/api/data",
				Method:            "GET",
				ClientIP:          "",
			},
			wantClientIPKey: false,
		},
		{
			name: "user limit exceeded with client IP",
			params: events.RateLimitHitParams{
				LimitType:         "user",
				Identifier:        "user-123",
				RequestsPerSecond: 100,
				Burst:             200,
				RetryAfterSeconds: 1,
				Path:              "/api/data",
				Method:            "GET",
				ClientIP:          "10.0.0.5",
			},
			wantClientIPKey: true,
		},
		{
			name: "user limit exceeded without client IP",
			params: events.RateLimitHitParams{
				LimitType:         "user",
				Identifier:        "user-456",
				RequestsPerSecond: 50,
				Burst:             100,
				RetryAfterSeconds: 2,
				Path:              "/upload",
				Method:            "POST",
				ClientIP:          "",
			},
			wantClientIPKey: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewRateLimitHit(tt.params))

			assertBaseFields(t, je, "rate_limit.hit")
			requireString(t, je.Payload, "limit_type", tt.params.LimitType)
			requireString(t, je.Payload, "identifier", tt.params.Identifier)
			requireNumber(t, je.Payload, "requests_per_second")
			requireNumber(t, je.Payload, "burst")
			requireNumber(t, je.Payload, "retry_after_seconds")
			requireString(t, je.Payload, "path", tt.params.Path)
			requireString(t, je.Payload, "method", tt.params.Method)

			if tt.wantClientIPKey {
				requireString(t, je.Payload, "client_ip", tt.params.ClientIP)
			} else {
				requireAbsent(t, je.Payload, "client_ip")
			}
		})
	}
}

// --- rate_limit.unidentified_client ---

func TestSchemaRateLimitUnidentifiedClient(t *testing.T) {
	tests := []struct {
		name   string
		params events.RateLimitUnidentifiedParams
	}{
		{name: "GET request", params: events.RateLimitUnidentifiedParams{Path: "/api/resource", Method: "GET"}},
		{name: "POST request", params: events.RateLimitUnidentifiedParams{Path: "/submit", Method: "POST"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewRateLimitUnidentified(tt.params))

			assertBaseFields(t, je, "rate_limit.unidentified_client")
			requireString(t, je.Payload, "path", tt.params.Path)
			requireString(t, je.Payload, "method", tt.params.Method)
		})
	}
}

// --- request.blocked ---

func TestSchemaRequestBlocked(t *testing.T) {
	tests := []struct {
		name   string
		params events.RequestBlockedParams
	}{
		{
			name: "blocked with client IP",
			params: events.RequestBlockedParams{
				Method:    "GET",
				Path:      "/admin",
				Reason:    "IP blocklist match",
				BlockedBy: "ip_blocklist",
				ClientIP:  "1.2.3.4",
			},
		},
		{
			name: "blocked without client IP",
			params: events.RequestBlockedParams{
				Method:    "POST",
				Path:      "/api/dangerous",
				Reason:    "security policy violation",
				BlockedBy: "security_headers",
				ClientIP:  "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewRequestBlocked(tt.params))

			assertBaseFields(t, je, "request.blocked")
			requireString(t, je.Payload, "method", tt.params.Method)
			requireString(t, je.Payload, "path", tt.params.Path)
			requireString(t, je.Payload, "reason", tt.params.Reason)
			requireString(t, je.Payload, "blocked_by", tt.params.BlockedBy)
			requireString(t, je.Payload, "client_ip", tt.params.ClientIP)
		})
	}
}

// --- request.slow ---

func TestSchemaRequestSlow(t *testing.T) {
	tests := []struct {
		name      string
		params    events.SlowRequestParams
		wantPath  string
		wantRoute string
	}{
		{
			name: "inbound",
			params: events.SlowRequestParams{
				Scope:            events.SlowScopeInbound,
				Method:           "GET",
				Path:             "/api/export",
				DurationSeconds:  7.412,
				ThresholdSeconds: 5,
				RequestID:        "req-123",
				TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
			},
			wantPath:  "/api/export",
			wantRoute: "",
		},
		{
			name: "egress",
			params: events.SlowRequestParams{
				Scope:            events.SlowScopeEgress,
				Method:           "POST",
				Route:            "openai",
				DurationSeconds:  62.1,
				ThresholdSeconds: 60,
				TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
			},
			wantPath:  "",
			wantRoute: "openai",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewRequestSlow(tt.params))

			assertBaseFields(t, je, "request.slow")
			requireString(t, je.Payload, "scope", tt.params.Scope)
			requireString(t, je.Payload, "method", tt.params.Method)
			requireString(t, je.Payload, "path", tt.wantPath)
			requireString(t, je.Payload, "route", tt.wantRoute)
			requireNumber(t, je.Payload, "duration_seconds")
			requireNumber(t, je.Payload, "threshold_seconds")

			// request_id and trace_id ride in the envelope; payload
			// additionalProperties is false, so they must not be duplicated.
			requireAbsent(t, je.Payload, "request_id")
			requireAbsent(t, je.Payload, "trace_id")
		})
	}
}

// --- tls.certificate_issued ---

func TestSchemaTLSCertificateIssued(t *testing.T) {
	tests := []struct {
		name   string
		params events.TLSCertificateIssuedParams
	}{
		{
			name: "letsencrypt certificate",
			params: events.TLSCertificateIssuedParams{
				Domain:    "example.com",
				Provider:  "letsencrypt",
				ExpiresAt: "2026-06-26T00:00:00Z",
			},
		},
		{
			name: "self-signed certificate",
			params: events.TLSCertificateIssuedParams{
				Domain:    "localhost",
				Provider:  "self-signed",
				ExpiresAt: "2027-03-26T00:00:00Z",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewTLSCertificateIssued(tt.params))

			assertBaseFields(t, je, "tls.certificate_issued")
			requireString(t, je.Payload, "domain", tt.params.Domain)
			requireString(t, je.Payload, "provider", tt.params.Provider)
			requireString(t, je.Payload, "expires_at", tt.params.ExpiresAt)
		})
	}
}

// --- user.created ---

func TestSchemaUserCreated(t *testing.T) {
	tests := []struct {
		name   string
		params events.UserCreatedParams
	}{
		{
			name:   "standard user creation",
			params: events.UserCreatedParams{IdentityID: "id-newuser001", Email: "newuser@example.com"},
		},
		{
			name:   "admin user creation",
			params: events.UserCreatedParams{IdentityID: "id-admin002", Email: "admin2@example.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewUserCreated(tt.params))

			assertBaseFields(t, je, "user.created")
			requireString(t, je.Payload, "identity_id", tt.params.IdentityID)
			requireString(t, je.Payload, "email", tt.params.Email)
		})
	}
}

// --- user.deleted ---

func TestSchemaUserDeleted(t *testing.T) {
	tests := []struct {
		name   string
		params events.UserDeletedParams
	}{
		{
			name:   "standard user deletion",
			params: events.UserDeletedParams{IdentityID: "id-olduser007", Email: "leavinguser@example.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewUserDeleted(tt.params))

			assertBaseFields(t, je, "user.deleted")
			requireString(t, je.Payload, "identity_id", tt.params.IdentityID)
			requireString(t, je.Payload, "email", tt.params.Email)
		})
	}
}

// --- tls.acme.chain_skipped ---

func TestSchemaTLSACMEChainSkipped(t *testing.T) {
	tests := []struct {
		name   string
		params events.TLSACMEChainSkippedParams
	}{
		{
			name: "zerossl skipped because email missing",
			params: events.TLSACMEChainSkippedParams{
				Provider:        "zerossl",
				Reason:          "email_not_configured",
				PrimaryProvider: "letsencrypt",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewTLSACMEChainSkipped(tt.params))
			assertBaseFields(t, je, "tls.acme.chain_skipped")
			requireString(t, je.Payload, "provider", tt.params.Provider)
			requireString(t, je.Payload, "reason", tt.params.Reason)
			requireString(t, je.Payload, "primary_provider", tt.params.PrimaryProvider)
		})
	}
}

// --- tls.acme.chain_fallback ---

func TestSchemaTLSACMEChainFallback(t *testing.T) {
	tests := []struct {
		name   string
		params events.TLSACMEChainFallbackParams
	}{
		{
			name: "letsencrypt -> zerossl upstream unreachable",
			params: events.TLSACMEChainFallbackParams{
				FromProvider: "letsencrypt",
				ToProvider:   "zerossl",
				Reason:       "upstream_unreachable",
				Domain:       "app.example.com",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewTLSACMEChainFallback(tt.params))
			assertBaseFields(t, je, "tls.acme.chain_fallback")
			requireString(t, je.Payload, "from_provider", tt.params.FromProvider)
			requireString(t, je.Payload, "to_provider", tt.params.ToProvider)
			requireString(t, je.Payload, "reason", tt.params.Reason)
			requireString(t, je.Payload, "domain", tt.params.Domain)
		})
	}
}

// --- tls.acme.chain_configured ---

func TestSchemaTLSACMEChainConfigured(t *testing.T) {
	tests := []struct {
		name   string
		params events.TLSACMEChainConfiguredParams
	}{
		{
			name: "letsencrypt + zerossl resolved",
			params: events.TLSACMEChainConfiguredParams{
				PrimaryProvider: "letsencrypt",
				ResolvedChain:   []string{"letsencrypt", "zerossl"},
				Domain:          "app.example.com",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewTLSACMEChainConfigured(tt.params))
			assertBaseFields(t, je, "tls.acme.chain_configured")
			requireString(t, je.Payload, "primary_provider", tt.params.PrimaryProvider)
			requireString(t, je.Payload, "domain", tt.params.Domain)

			chain, ok := je.Payload["resolved_chain"].([]any)
			if !ok {
				t.Fatalf("resolved_chain type = %T, want []any", je.Payload["resolved_chain"])
			}
			if len(chain) != len(tt.params.ResolvedChain) {
				t.Fatalf("resolved_chain len = %d, want %d", len(chain), len(tt.params.ResolvedChain))
			}
			for i, v := range chain {
				got, ok := v.(string)
				if !ok {
					t.Errorf("resolved_chain[%d] type = %T, want string", i, v)
					continue
				}
				if got != tt.params.ResolvedChain[i] {
					t.Errorf("resolved_chain[%d] = %q, want %q", i, got, tt.params.ResolvedChain[i])
				}
			}
		})
	}
}

// --- tls.acme.provider_deprecated ---

func TestSchemaTLSACMEProviderDeprecated(t *testing.T) {
	tests := []struct {
		name   string
		params events.TLSACMEProviderDeprecatedParams
	}{
		{
			name: "buypass deprecated",
			params: events.TLSACMEProviderDeprecatedParams{
				Provider: "buypass",
				Reason:   "directory_returns_403",
				Guidance: "consider provider: letsencrypt with tls.email",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			je := marshalEvent(t, events.NewTLSACMEProviderDeprecated(tt.params))
			assertBaseFields(t, je, "tls.acme.provider_deprecated")
			requireString(t, je.Payload, "provider", tt.params.Provider)
			requireString(t, je.Payload, "reason", tt.params.Reason)
			requireString(t, je.Payload, "guidance", tt.params.Guidance)
		})
	}
}

// TestCoreEventTypeConstantsAreNonEmpty verifies that the set of well-known
// event type constants defined in the domain/events package are non-empty
// strings. It does NOT assert a fixed count because the schema is
// forward-compatible: new event types may be added at any time without
// breaking existing consumers or this test.
func TestCoreEventTypeConstantsAreNonEmpty(t *testing.T) {
	knownTypes := []string{
		events.EventTypeProxyStarted,
		events.EventTypeProxyKratosFlow,
		events.EventTypeAuthSuccess,
		events.EventTypeAuthFailed,
		events.EventTypeRateLimitHit,
		events.EventTypeRateLimitUnidentified,
		events.EventTypeRequestBlocked,
		events.EventTypeTLSCertificateIssued,
		events.EventTypeTLSACMEChainSkipped,
		events.EventTypeTLSACMEChainFallback,
		events.EventTypeTLSACMEChainConfigured,
		events.EventTypeTLSACMEProviderDeprecated,
		events.EventTypeUserCreated,
		events.EventTypeUserDeleted,
	}

	for _, et := range knownTypes {
		if et == "" {
			t.Errorf("event type constant is empty — check domain/events package")
		}
	}
}

// TestSchemaVersionIsV1 verifies that the SchemaVersion constant has not been
// changed without updating the JSON schema file.
func TestSchemaVersionIsV1(t *testing.T) {
	if events.SchemaVersion != "v1" {
		t.Errorf("SchemaVersion = %q, want %q — update schema/v1/event.json and bump the $id when changing the version", events.SchemaVersion, "v1")
	}
}

// TestEventTypePatternForwardCompatibility verifies that the event_type field
// accepts unknown event types (forward-compatibility). Consumers running on an
// older schema version must not reject events emitted by a newer producer that
// introduces additional event types.
func TestEventTypePatternForwardCompatibility(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		wantOK    bool
	}{
		// Known event types continue to work.
		{name: "proxy.started", eventType: events.EventTypeProxyStarted, wantOK: true},
		{name: "auth.success", eventType: events.EventTypeAuthSuccess, wantOK: true},
		{name: "rate_limit.hit", eventType: events.EventTypeRateLimitHit, wantOK: true},
		// Unknown future event types must also be accepted — this is the
		// forward-compatibility requirement from issue #508.
		{name: "future single segment", eventType: "newplugin", wantOK: true},
		{name: "future two segments", eventType: "newplugin.action", wantOK: true},
		{name: "future three segments", eventType: "newplugin.sub.action", wantOK: true},
		{name: "future with digits", eventType: "plugin2.event3", wantOK: true},
		{name: "future with underscores", eventType: "new_plugin.some_action", wantOK: true},
		// Values that do not match the pattern must be rejected.
		{name: "empty string", eventType: "", wantOK: false},
		{name: "starts with digit", eventType: "1plugin.action", wantOK: false},
		{name: "starts with dot", eventType: ".auth.success", wantOK: false},
		{name: "ends with dot", eventType: "auth.success.", wantOK: false},
		{name: "uppercase letter", eventType: "Auth.success", wantOK: false},
		{name: "consecutive dots", eventType: "auth..success", wantOK: false},
		{name: "contains space", eventType: "auth success", wantOK: false},
		{name: "contains hyphen", eventType: "auth-success", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := eventTypeMatchesSchemaPattern(tt.eventType)
			if got != tt.wantOK {
				t.Errorf("eventTypeMatchesSchemaPattern(%q) = %v, want %v", tt.eventType, got, tt.wantOK)
			}
		})
	}
}
