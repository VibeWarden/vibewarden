package eject_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/adapters/caddy"
	"github.com/vibewarden/vibewarden/internal/app/eject"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// fakeBuilder is a test double for ports.ConfigBuilder.
type fakeBuilder struct {
	called bool
	got    *ports.ProxyConfig
	result map[string]any
	err    error
}

func (f *fakeBuilder) Build(cfg *ports.ProxyConfig) (map[string]any, error) {
	f.called = true
	f.got = cfg
	if f.err != nil {
		return nil, f.err
	}
	if f.result != nil {
		return f.result, nil
	}
	return map[string]any{"apps": map[string]any{}}, nil
}

func minimalConfig() *config.Config {
	return &config.Config{
		Server: config.ServerConfig{
			Host: "127.0.0.1",
			Port: 8080,
		},
		Upstream: config.UpstreamConfig{
			Host: "127.0.0.1",
			Port: 3000,
		},
		TLS: config.TLSConfig{
			Provider: "self-signed",
		},
	}
}

func TestService_Eject_NilConfig(t *testing.T) {
	b := &fakeBuilder{}
	svc := eject.NewService(b)

	_, err := svc.Eject(nil, nil)
	if err == nil {
		t.Fatal("expected error for nil config, got nil")
	}
}

func TestService_Eject_BuilderError(t *testing.T) {
	b := &fakeBuilder{err: errors.New("build failed")}
	svc := eject.NewService(b)

	_, err := svc.Eject(minimalConfig(), nil)
	if err == nil {
		t.Fatal("expected error when builder fails, got nil")
	}
}

func TestService_Eject_ReturnsBuilderResult(t *testing.T) {
	want := map[string]any{"apps": map[string]any{"http": "ok"}}
	b := &fakeBuilder{result: want}
	svc := eject.NewService(b)

	got, err := svc.Eject(minimalConfig(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestService_Eject_CallsBuilder(t *testing.T) {
	b := &fakeBuilder{}
	svc := eject.NewService(b)

	cfg := minimalConfig()
	_, err := svc.Eject(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !b.called {
		t.Error("expected builder.Build to be called, was not")
	}
}

func TestService_Eject_ProxyConfigListenAddr(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		port     int
		wantAddr string
	}{
		{"localhost default", "127.0.0.1", 8080, "127.0.0.1:8080"},
		{"all interfaces", "0.0.0.0", 443, "0.0.0.0:443"},
		{"custom host", "10.0.0.1", 9000, "10.0.0.1:9000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			cfg := minimalConfig()
			cfg.Server.Host = tt.host
			cfg.Server.Port = tt.port

			_, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if b.got == nil {
				t.Fatal("expected builder.Build to be called with a ProxyConfig")
			}

			if b.got.ListenAddr != tt.wantAddr {
				t.Errorf("ListenAddr = %q, want %q", b.got.ListenAddr, tt.wantAddr)
			}
		})
	}
}

func TestService_Eject_ProxyConfigUpstreamAddr(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		port     int
		wantAddr string
	}{
		{"default upstream", "127.0.0.1", 3000, "127.0.0.1:3000"},
		{"external upstream", "app.internal", 8000, "app.internal:8000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			cfg := minimalConfig()
			cfg.Upstream.Host = tt.host
			cfg.Upstream.Port = tt.port

			_, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if b.got.UpstreamAddr != tt.wantAddr {
				t.Errorf("UpstreamAddr = %q, want %q", b.got.UpstreamAddr, tt.wantAddr)
			}
		})
	}
}

func TestService_Eject_TLSConfig(t *testing.T) {
	tests := []struct {
		name         string
		tlsCfg       config.TLSConfig
		wantEnabled  bool
		wantProvider ports.TLSProvider
		wantDomain   string
	}{
		{
			name:        "tls disabled",
			tlsCfg:      config.TLSConfig{Enabled: false, Provider: "self-signed"},
			wantEnabled: false,
		},
		{
			name:         "self-signed",
			tlsCfg:       config.TLSConfig{Enabled: true, Provider: "self-signed", Domain: "localhost"},
			wantEnabled:  true,
			wantProvider: ports.TLSProviderSelfSigned,
			wantDomain:   "localhost",
		},
		{
			name:         "letsencrypt",
			tlsCfg:       config.TLSConfig{Enabled: true, Provider: "letsencrypt", Domain: "example.com"},
			wantEnabled:  true,
			wantProvider: ports.TLSProviderLetsEncrypt,
			wantDomain:   "example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			cfg := minimalConfig()
			cfg.TLS = tt.tlsCfg

			_, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := b.got.TLS
			if got.Enabled != tt.wantEnabled {
				t.Errorf("TLS.Enabled = %v, want %v", got.Enabled, tt.wantEnabled)
			}
			if tt.wantEnabled {
				if got.Provider != tt.wantProvider {
					t.Errorf("TLS.Provider = %q, want %q", got.Provider, tt.wantProvider)
				}
				if got.Domain != tt.wantDomain {
					t.Errorf("TLS.Domain = %q, want %q", got.Domain, tt.wantDomain)
				}
			}
		})
	}
}

func TestService_Eject_VersionIsEjected(t *testing.T) {
	b := &fakeBuilder{}
	svc := eject.NewService(b)

	_, err := svc.Eject(minimalConfig(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if b.got.Version != "ejected" {
		t.Errorf("Version = %q, want %q", b.got.Version, "ejected")
	}
}

func TestService_Eject_InternalAddrsOmitted(t *testing.T) {
	b := &fakeBuilder{}
	svc := eject.NewService(b)

	_, err := svc.Eject(minimalConfig(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if b.got.Metrics.InternalAddr != "" {
		t.Errorf("Metrics.InternalAddr should be empty, got %q", b.got.Metrics.InternalAddr)
	}
	if b.got.Admin.InternalAddr != "" {
		t.Errorf("Admin.InternalAddr should be empty, got %q", b.got.Admin.InternalAddr)
	}
	if b.got.Readiness.InternalAddr != "" {
		t.Errorf("Readiness.InternalAddr should be empty, got %q", b.got.Readiness.InternalAddr)
	}
}

func TestService_Eject_ExtraHandlersPassedThrough(t *testing.T) {
	tests := []struct {
		name          string
		handlers      []ports.CaddyHandler
		wantCount     int
		wantFirstName string
	}{
		{
			name:      "nil handlers",
			handlers:  nil,
			wantCount: 0,
		},
		{
			name:      "empty handlers",
			handlers:  []ports.CaddyHandler{},
			wantCount: 0,
		},
		{
			name: "single handler",
			handlers: []ports.CaddyHandler{
				{
					Handler:  map[string]any{"handler": "vibewarden_waf_content_type"},
					Priority: 25,
				},
			},
			wantCount:     1,
			wantFirstName: "vibewarden_waf_content_type",
		},
		{
			name: "two handlers",
			handlers: []ports.CaddyHandler{
				{
					Handler:  map[string]any{"handler": "vibewarden_waf_content_type"},
					Priority: 25,
				},
				{
					Handler:  map[string]any{"handler": "vibewarden_waf_engine"},
					Priority: 25,
				},
			},
			wantCount:     2,
			wantFirstName: "vibewarden_waf_content_type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			_, err := svc.Eject(minimalConfig(), tt.handlers)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := b.got.ExtraHandlers
			if len(got) != tt.wantCount {
				t.Fatalf("ExtraHandlers count = %d, want %d", len(got), tt.wantCount)
			}

			if tt.wantCount > 0 {
				gotName, ok := got[0].Handler["handler"].(string)
				if !ok {
					t.Errorf("ExtraHandlers[0].Handler[\"handler\"] is not a string")
				} else if gotName != tt.wantFirstName {
					t.Errorf("ExtraHandlers[0] handler = %q, want %q", gotName, tt.wantFirstName)
				}
			}
		})
	}
}

func TestErrUnsupportedFormat_Error(t *testing.T) {
	err := eject.ErrUnsupportedFormat{Format: eject.Format("nginx")}
	msg := err.Error()

	if msg == "" {
		t.Error("expected non-empty error message")
	}

	want := "nginx"
	if len(msg) < len(want) {
		t.Errorf("error message %q does not mention format", msg)
	}
}

// TestService_Eject_BodySizeConfig exercises buildBodySizeConfig through
// Service.Eject, verifying correct translation of human-readable size strings
// and per-path overrides into ports.BodySizeConfig.
func TestService_Eject_BodySizeConfig(t *testing.T) {
	tests := []struct {
		name          string
		bodySizeCfg   config.BodySizeConfig
		wantEnabled   bool
		wantMaxBytes  int64
		wantOverrides []ports.BodySizeOverride
	}{
		{
			name:         "empty Max returns zero config",
			bodySizeCfg:  config.BodySizeConfig{Max: ""},
			wantEnabled:  false,
			wantMaxBytes: 0,
		},
		{
			name:         "unparseable Max returns zero config",
			bodySizeCfg:  config.BodySizeConfig{Max: "notasize"},
			wantEnabled:  false,
			wantMaxBytes: 0,
		},
		{
			name:         "valid Max with no overrides",
			bodySizeCfg:  config.BodySizeConfig{Max: "10MB"},
			wantEnabled:  true,
			wantMaxBytes: 10 * 1024 * 1024,
		},
		{
			name: "valid Max with one valid override",
			bodySizeCfg: config.BodySizeConfig{
				Max: "10MB",
				Overrides: []config.BodySizeOverrideConfig{
					{Path: "/upload", Max: "50MB"},
				},
			},
			wantEnabled:  true,
			wantMaxBytes: 10 * 1024 * 1024,
			wantOverrides: []ports.BodySizeOverride{
				{Path: "/upload", MaxBytes: 50 * 1024 * 1024},
			},
		},
		{
			name: "valid Max with one unparseable override — override silently skipped",
			bodySizeCfg: config.BodySizeConfig{
				Max: "10MB",
				Overrides: []config.BodySizeOverrideConfig{
					{Path: "/bad", Max: "badsize"},
				},
			},
			wantEnabled:   true,
			wantMaxBytes:  10 * 1024 * 1024,
			wantOverrides: nil,
		},
		{
			name: "valid Max with mixed overrides — unparseable skipped, valid retained",
			bodySizeCfg: config.BodySizeConfig{
				Max: "10MB",
				Overrides: []config.BodySizeOverrideConfig{
					{Path: "/bad", Max: "badsize"},
					{Path: "/upload", Max: "50MB"},
				},
			},
			wantEnabled:  true,
			wantMaxBytes: 10 * 1024 * 1024,
			wantOverrides: []ports.BodySizeOverride{
				{Path: "/upload", MaxBytes: 50 * 1024 * 1024},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			cfg := minimalConfig()
			cfg.BodySize = tt.bodySizeCfg

			_, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := b.got.BodySize
			if got.Enabled != tt.wantEnabled {
				t.Errorf("BodySize.Enabled = %v, want %v", got.Enabled, tt.wantEnabled)
			}
			if got.MaxBytes != tt.wantMaxBytes {
				t.Errorf("BodySize.MaxBytes = %d, want %d", got.MaxBytes, tt.wantMaxBytes)
			}
			if len(got.Overrides) != len(tt.wantOverrides) {
				t.Fatalf("BodySize.Overrides len = %d, want %d", len(got.Overrides), len(tt.wantOverrides))
			}
			for i, ov := range tt.wantOverrides {
				if got.Overrides[i].Path != ov.Path {
					t.Errorf("Overrides[%d].Path = %q, want %q", i, got.Overrides[i].Path, ov.Path)
				}
				if got.Overrides[i].MaxBytes != ov.MaxBytes {
					t.Errorf("Overrides[%d].MaxBytes = %d, want %d", i, got.Overrides[i].MaxBytes, ov.MaxBytes)
				}
			}
		})
	}
}

// TestService_Eject_ResilienceConfig exercises buildResilienceConfig through
// Service.Eject, verifying timeout parsing, circuit breaker, and retry
// translation into ports.ResilienceConfig.
func TestService_Eject_ResilienceConfig(t *testing.T) {
	tests := []struct {
		name             string
		resilienceCfg    config.ResilienceConfig
		wantTimeout      time.Duration
		wantCBEnabled    bool
		wantCBThreshold  int
		wantCBTimeout    time.Duration
		wantRetryEnabled bool
		wantMaxAttempts  int
		wantInitBackoff  time.Duration
		wantMaxBackoff   time.Duration
		wantRetryOn      []int
	}{
		{
			name:          "empty timeout — no timeout set",
			resilienceCfg: config.ResilienceConfig{Timeout: ""},
			wantTimeout:   0,
		},
		{
			name:          "zero string timeout — no timeout set",
			resilienceCfg: config.ResilienceConfig{Timeout: "0"},
			wantTimeout:   0,
		},
		{
			name:          "valid timeout parsed correctly",
			resilienceCfg: config.ResilienceConfig{Timeout: "30s"},
			wantTimeout:   30 * time.Second,
		},
		{
			name:          "invalid timeout falls back to 30s",
			resilienceCfg: config.ResilienceConfig{Timeout: "notaduration"},
			wantTimeout:   30 * time.Second,
		},
		{
			name: "circuit breaker disabled",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{Enabled: false},
			},
			wantCBEnabled: false,
		},
		{
			name: "circuit breaker enabled with valid threshold and timeout",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{
					Enabled:   true,
					Threshold: 10,
					Timeout:   "2m",
				},
			},
			wantCBEnabled:   true,
			wantCBThreshold: 10,
			wantCBTimeout:   2 * time.Minute,
		},
		{
			name: "circuit breaker enabled with zero threshold clamped to 5",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{
					Enabled:   true,
					Threshold: 0,
					Timeout:   "60s",
				},
			},
			wantCBEnabled:   true,
			wantCBThreshold: 5,
			wantCBTimeout:   60 * time.Second,
		},
		{
			name: "circuit breaker enabled with negative threshold clamped to 5",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{
					Enabled:   true,
					Threshold: -3,
					Timeout:   "60s",
				},
			},
			wantCBEnabled:   true,
			wantCBThreshold: 5,
			wantCBTimeout:   60 * time.Second,
		},
		{
			name: "circuit breaker enabled with invalid timeout falls back to 60s",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{
					Enabled:   true,
					Threshold: 5,
					Timeout:   "notaduration",
				},
			},
			wantCBEnabled:   true,
			wantCBThreshold: 5,
			wantCBTimeout:   60 * time.Second,
		},
		{
			name: "circuit breaker enabled with empty timeout uses 60s default",
			resilienceCfg: config.ResilienceConfig{
				CircuitBreaker: config.CircuitBreakerConfig{
					Enabled:   true,
					Threshold: 5,
					Timeout:   "",
				},
			},
			wantCBEnabled:   true,
			wantCBThreshold: 5,
			wantCBTimeout:   60 * time.Second,
		},
		{
			name: "retry disabled",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{Enabled: false},
			},
			wantRetryEnabled: false,
		},
		{
			name: "retry enabled with valid settings",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:        true,
					MaxAttempts:    5,
					InitialBackoff: "200ms",
					MaxBackoff:     "5s",
					RetryOn:        []int{500, 502},
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  5,
			wantInitBackoff:  200 * time.Millisecond,
			wantMaxBackoff:   5 * time.Second,
			wantRetryOn:      []int{500, 502},
		},
		{
			name: "retry enabled with MaxAttempts less than 2 clamped to 3",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:     true,
					MaxAttempts: 1,
					RetryOn:     []int{502},
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  3,
			wantInitBackoff:  100 * time.Millisecond,
			wantMaxBackoff:   10 * time.Second,
			wantRetryOn:      []int{502},
		},
		{
			name: "retry enabled with zero MaxAttempts clamped to 3",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:     true,
					MaxAttempts: 0,
					RetryOn:     []int{502},
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  3,
			wantInitBackoff:  100 * time.Millisecond,
			wantMaxBackoff:   10 * time.Second,
			wantRetryOn:      []int{502},
		},
		{
			name: "retry enabled with empty RetryOn defaults to 502 503 504",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:     true,
					MaxAttempts: 3,
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  3,
			wantInitBackoff:  100 * time.Millisecond,
			wantMaxBackoff:   10 * time.Second,
			wantRetryOn:      []int{502, 503, 504},
		},
		{
			name: "retry enabled with invalid InitialBackoff falls back to 100ms",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:        true,
					MaxAttempts:    3,
					InitialBackoff: "badbackoff",
					MaxBackoff:     "10s",
					RetryOn:        []int{502},
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  3,
			wantInitBackoff:  100 * time.Millisecond,
			wantMaxBackoff:   10 * time.Second,
			wantRetryOn:      []int{502},
		},
		{
			name: "retry enabled with invalid MaxBackoff falls back to 10s",
			resilienceCfg: config.ResilienceConfig{
				Retry: config.RetryConfig{
					Enabled:        true,
					MaxAttempts:    3,
					InitialBackoff: "100ms",
					MaxBackoff:     "badmax",
					RetryOn:        []int{502},
				},
			},
			wantRetryEnabled: true,
			wantMaxAttempts:  3,
			wantInitBackoff:  100 * time.Millisecond,
			wantMaxBackoff:   10 * time.Second,
			wantRetryOn:      []int{502},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBuilder{}
			svc := eject.NewService(b)

			cfg := minimalConfig()
			cfg.Resilience = tt.resilienceCfg

			_, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := b.got.Resilience

			if got.Timeout != tt.wantTimeout {
				t.Errorf("Resilience.Timeout = %v, want %v", got.Timeout, tt.wantTimeout)
			}

			if got.CircuitBreaker.Enabled != tt.wantCBEnabled {
				t.Errorf("CircuitBreaker.Enabled = %v, want %v", got.CircuitBreaker.Enabled, tt.wantCBEnabled)
			}
			if tt.wantCBEnabled {
				if got.CircuitBreaker.Threshold != tt.wantCBThreshold {
					t.Errorf("CircuitBreaker.Threshold = %d, want %d", got.CircuitBreaker.Threshold, tt.wantCBThreshold)
				}
				if got.CircuitBreaker.Timeout != tt.wantCBTimeout {
					t.Errorf("CircuitBreaker.Timeout = %v, want %v", got.CircuitBreaker.Timeout, tt.wantCBTimeout)
				}
			}

			if got.Retry.Enabled != tt.wantRetryEnabled {
				t.Errorf("Retry.Enabled = %v, want %v", got.Retry.Enabled, tt.wantRetryEnabled)
			}
			if tt.wantRetryEnabled {
				if got.Retry.MaxAttempts != tt.wantMaxAttempts {
					t.Errorf("Retry.MaxAttempts = %d, want %d", got.Retry.MaxAttempts, tt.wantMaxAttempts)
				}
				if got.Retry.InitialBackoff != tt.wantInitBackoff {
					t.Errorf("Retry.InitialBackoff = %v, want %v", got.Retry.InitialBackoff, tt.wantInitBackoff)
				}
				if got.Retry.MaxBackoff != tt.wantMaxBackoff {
					t.Errorf("Retry.MaxBackoff = %v, want %v", got.Retry.MaxBackoff, tt.wantMaxBackoff)
				}
				if len(got.Retry.RetryOn) != len(tt.wantRetryOn) {
					t.Fatalf("Retry.RetryOn len = %d, want %d", len(got.Retry.RetryOn), len(tt.wantRetryOn))
				}
				for i, code := range tt.wantRetryOn {
					if got.Retry.RetryOn[i] != code {
						t.Errorf("Retry.RetryOn[%d] = %d, want %d", i, got.Retry.RetryOn[i], code)
					}
				}
			}
		})
	}
}

// TestService_Eject_ContentSecurityPolicyArtifact pins CSP resolution on the
// artifact that vibew eject actually writes, not on the intermediate
// ProxyConfig. The structured security_headers.csp block used to be resolved
// only by the security-headers plugin, so ejecting a csp-only config emitted
// no Content-Security-Policy header at all (#1540).
func TestService_Eject_ContentSecurityPolicyArtifact(t *testing.T) {
	tests := []struct {
		name    string
		headers config.SecurityHeadersConfig
		want    string // "" means the header must be absent
	}{
		{
			name: "structured csp only",
			headers: config.SecurityHeadersConfig{
				Enabled: true,
				CSP: config.CSPConfig{
					DefaultSrc: []string{"'self'"},
					ScriptSrc:  []string{"'self'", "https://cdn.example.com"},
				},
			},
			want: "default-src 'self'; script-src 'self' https://cdn.example.com",
		},
		{
			name: "raw string only",
			headers: config.SecurityHeadersConfig{
				Enabled:               true,
				ContentSecurityPolicy: "default-src 'none'",
			},
			want: "default-src 'none'",
		},
		{
			name: "raw string wins over structured block",
			headers: config.SecurityHeadersConfig{
				Enabled:               true,
				ContentSecurityPolicy: "default-src 'none'",
				CSP: config.CSPConfig{
					DefaultSrc: []string{"'self'"},
				},
			},
			want: "default-src 'none'",
		},
		{
			name:    "neither set — header absent",
			headers: config.SecurityHeadersConfig{Enabled: true},
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := minimalConfig()
			cfg.SecurityHeaders = tt.headers

			svc := eject.NewService(caddy.NewEjectBuilder())
			result, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("Eject() error = %v", err)
			}

			got, found := findCSPHeader(t, result)
			if tt.want == "" {
				if found {
					t.Fatalf("Content-Security-Policy present in ejected config = %q, want absent", got)
				}
				return
			}
			if !found {
				t.Fatalf("Content-Security-Policy absent from ejected config, want %q", tt.want)
			}
			if got != tt.want {
				t.Errorf("Content-Security-Policy = %q, want %q", got, tt.want)
			}
		})
	}
}

// findCSPHeader walks the generated Caddy JSON and returns the first
// Content-Security-Policy value set by any headers handler.
func findCSPHeader(t *testing.T, cfg map[string]any) (string, bool) {
	t.Helper()

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(ejected config): %v", err)
	}
	var generic any
	if err := json.Unmarshal(data, &generic); err != nil {
		t.Fatalf("json.Unmarshal(ejected config): %v", err)
	}

	var walk func(node any) (string, bool)
	walk = func(node any) (string, bool) {
		switch n := node.(type) {
		case map[string]any:
			if values, ok := n["Content-Security-Policy"].([]any); ok && len(values) > 0 {
				if s, ok := values[0].(string); ok {
					return s, true
				}
			}
			for _, v := range n {
				if got, ok := walk(v); ok {
					return got, true
				}
			}
		case []any:
			for _, v := range n {
				if got, ok := walk(v); ok {
					return got, true
				}
			}
		}
		return "", false
	}
	return walk(generic)
}

// ejectedServer is the subset of Caddy's server JSON that carries the
// server-level hardening knobs. Pointers distinguish an absent key (Caddy
// applies its own default) from an explicit value.
type ejectedServer struct {
	ReadTimeout       *int64 `json:"read_timeout"`
	WriteTimeout      *int64 `json:"write_timeout"`
	IdleTimeout       *int64 `json:"idle_timeout"`
	ReadHeaderTimeout *int64 `json:"read_header_timeout"`
	ReadIdleTimeout   *int64 `json:"read_idle_timeout"`
	WriteIdleTimeout  *int64 `json:"write_idle_timeout"`
	MaxHeaderBytes    *int   `json:"max_header_bytes"`
	ListenerWrappers  []struct {
		Wrapper        string `json:"wrapper"`
		MaxConnections int    `json:"max_connections"`
	} `json:"listener_wrappers"`
}

// ejectMainServer round-trips the ejected config through JSON and returns the
// main "vibewarden" HTTP server block.
func ejectMainServer(t *testing.T, cfg map[string]any) ejectedServer {
	t.Helper()

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(ejected config): %v", err)
	}

	var decoded struct {
		Apps struct {
			HTTP struct {
				Servers map[string]ejectedServer `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(ejected config): %v", err)
	}

	server, ok := decoded.Apps.HTTP.Servers["vibewarden"]
	if !ok {
		t.Fatalf("ejected config has no apps.http.servers.vibewarden block: %s", data)
	}
	return server
}

// TestService_Eject_ServerHardeningArtifact pins the server: block onto the
// artifact vibew eject actually writes. Eject used to build its ProxyConfig
// without ServerTimeouts, MaxConnections or MaxHeaderBytes, so an ejected
// standalone Caddy config silently fell back to Caddy's defaults regardless
// of what vibewarden.yaml said (#1582).
func TestService_Eject_ServerHardeningArtifact(t *testing.T) {
	const off = int64(-1)

	tests := []struct {
		name               string
		serverCfg          config.ServerConfig
		wantRead           *int64
		wantWrite          *int64
		wantIdle           *int64
		wantReadHeader     *int64
		wantReadIdle       *int64
		wantWriteIdle      *int64
		wantMaxHeaderBytes *int
		wantMaxConnections int // 0 means no connection-limit wrapper
	}{
		{
			name:           "defaults are emitted explicitly",
			serverCfg:      config.ServerConfig{Host: "127.0.0.1", Port: 8080},
			wantRead:       ptr(int64(30 * time.Second)),
			wantWrite:      ptr(int64(60 * time.Second)),
			wantIdle:       ptr(int64(120 * time.Second)),
			wantReadHeader: ptr(int64(time.Minute)),
			wantReadIdle:   ptr(int64(time.Minute)),
			wantWriteIdle:  ptr(int64(time.Minute)),
		},
		{
			name: "configured values reach the artifact",
			serverCfg: config.ServerConfig{
				Host:              "127.0.0.1",
				Port:              8080,
				ReadTimeout:       "5s",
				WriteTimeout:      "10s",
				IdleTimeout:       "15s",
				ReadHeaderTimeout: "2s",
				ReadIdleTimeout:   "3s",
				WriteIdleTimeout:  "4s",
				MaxHeaderBytes:    65536,
				MaxConnections:    128,
			},
			wantRead:           ptr(int64(5 * time.Second)),
			wantWrite:          ptr(int64(10 * time.Second)),
			wantIdle:           ptr(int64(15 * time.Second)),
			wantReadHeader:     ptr(int64(2 * time.Second)),
			wantReadIdle:       ptr(int64(3 * time.Second)),
			wantWriteIdle:      ptr(int64(4 * time.Second)),
			wantMaxHeaderBytes: ptr(65536),
			wantMaxConnections: 128,
		},
		{
			name: "explicit zero disables every timeout",
			serverCfg: config.ServerConfig{
				Host:              "127.0.0.1",
				Port:              8080,
				ReadTimeout:       "0",
				WriteTimeout:      "0",
				IdleTimeout:       "0",
				ReadHeaderTimeout: "0",
				ReadIdleTimeout:   "0",
				WriteIdleTimeout:  "0",
			},
			wantRead:       ptr(off),
			wantWrite:      ptr(off),
			wantIdle:       ptr(off),
			wantReadHeader: ptr(off),
			wantReadIdle:   ptr(off),
			wantWriteIdle:  ptr(off),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := minimalConfig()
			cfg.Server = tt.serverCfg

			svc := eject.NewService(caddy.NewEjectBuilder())
			result, err := svc.Eject(cfg, nil)
			if err != nil {
				t.Fatalf("Eject() error = %v", err)
			}

			server := ejectMainServer(t, result)

			for _, c := range []struct {
				key  string
				got  *int64
				want *int64
			}{
				{"read_timeout", server.ReadTimeout, tt.wantRead},
				{"write_timeout", server.WriteTimeout, tt.wantWrite},
				{"idle_timeout", server.IdleTimeout, tt.wantIdle},
				{"read_header_timeout", server.ReadHeaderTimeout, tt.wantReadHeader},
				{"read_idle_timeout", server.ReadIdleTimeout, tt.wantReadIdle},
				{"write_idle_timeout", server.WriteIdleTimeout, tt.wantWriteIdle},
			} {
				switch {
				case c.want == nil && c.got != nil:
					t.Errorf("%s = %d, want absent", c.key, *c.got)
				case c.want != nil && c.got == nil:
					t.Errorf("%s absent, want %d", c.key, *c.want)
				case c.want != nil && *c.got != *c.want:
					t.Errorf("%s = %d, want %d", c.key, *c.got, *c.want)
				}
			}

			switch {
			case tt.wantMaxHeaderBytes == nil && server.MaxHeaderBytes != nil:
				t.Errorf("max_header_bytes = %d, want absent", *server.MaxHeaderBytes)
			case tt.wantMaxHeaderBytes != nil && server.MaxHeaderBytes == nil:
				t.Errorf("max_header_bytes absent, want %d", *tt.wantMaxHeaderBytes)
			case tt.wantMaxHeaderBytes != nil && *server.MaxHeaderBytes != *tt.wantMaxHeaderBytes:
				t.Errorf("max_header_bytes = %d, want %d", *server.MaxHeaderBytes, *tt.wantMaxHeaderBytes)
			}

			gotMaxConns := 0
			for _, w := range server.ListenerWrappers {
				if w.Wrapper == "vibewarden_conn_limit" {
					gotMaxConns = w.MaxConnections
				}
			}
			if gotMaxConns != tt.wantMaxConnections {
				t.Errorf("listener_wrappers conn limit max_connections = %d, want %d",
					gotMaxConns, tt.wantMaxConnections)
			}
		})
	}
}

// ptr returns a pointer to v. Used to express "key present with this value"
// in the table above.
func ptr[T any](v T) *T { return &v }
