package caddy

import (
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/ports"
)

// TestBuildCatchAllHandlers_Order pins the middleware chain order invariant.
// The strip-user-headers handler must be at index 0 and the reverse_proxy
// handler must be the last element.
func TestBuildCatchAllHandlers_Order(t *testing.T) {
	cfg := &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
	}

	handlers, err := buildCatchAllHandlers(cfg)
	if err != nil {
		t.Fatalf("buildCatchAllHandlers() unexpected error: %v", err)
	}
	if len(handlers) == 0 {
		t.Fatal("handlers slice is empty")
	}

	// Index 0 must be the strip-user-headers handler.
	first := handlers[0]
	if first["handler"] != "headers" {
		t.Errorf("handlers[0].handler = %q, want %q", first["handler"], "headers")
	}
	req, ok := first["request"].(map[string]any)
	if !ok {
		t.Fatal("handlers[0].request is not a map")
	}
	del, ok := req["delete"].([]string)
	if !ok || len(del) == 0 {
		t.Fatal("handlers[0].request.delete is not a non-empty []string")
	}

	// Last must be the reverse_proxy handler.
	last := handlers[len(handlers)-1]
	if last["handler"] != "reverse_proxy" {
		t.Errorf("handlers[last].handler = %q, want %q", last["handler"], "reverse_proxy")
	}
}

// TestBuildCatchAllHandlers_FullChainOrder verifies the full chain ordering when
// all optional middleware is enabled.
func TestBuildCatchAllHandlers_FullChainOrder(t *testing.T) {
	cfg := &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
		SecurityHeaders: ports.SecurityHeadersConfig{
			Enabled: true,
		},
		ResponseHeaders: ports.ResponseHeadersConfig{
			Enabled: true,
			Set:     map[string]string{"X-Test": "1"},
		},
		BodySize: ports.BodySizeConfig{
			Enabled:  true,
			MaxBytes: 1024,
		},
		Compression: ports.CompressionConfig{
			Enabled: true,
		},
	}

	handlers, err := buildCatchAllHandlers(cfg)
	if err != nil {
		t.Fatalf("buildCatchAllHandlers() unexpected error: %v", err)
	}

	// headers (strip) at 0, reverse_proxy last.
	if handlers[0]["handler"] != "headers" {
		t.Errorf("index 0: want headers strip handler, got %q", handlers[0]["handler"])
	}
	if handlers[len(handlers)-1]["handler"] != "reverse_proxy" {
		t.Errorf("last: want reverse_proxy, got %q", handlers[len(handlers)-1]["handler"])
	}
}

// TestBuildCatchAllHandlers_SlowRequestPlacement pins the slow-request handler
// to index 1, immediately after the header strip. Anything further down would
// leave part of the chain outside the measured span.
//
// This is a structural check only: slow_request_integration_test.go proves the
// handler is actually reached and actually increments the counter.
func TestBuildCatchAllHandlers_SlowRequestPlacement(t *testing.T) {
	cfg := &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
		SlowRequest: ports.SlowRequestConfig{
			Enabled:   true,
			Threshold: 5 * time.Second,
		},
	}

	handlers, err := buildCatchAllHandlers(cfg)
	if err != nil {
		t.Fatalf("buildCatchAllHandlers() unexpected error: %v", err)
	}
	if len(handlers) < 2 {
		t.Fatalf("handlers = %v, want at least 2", handlers)
	}
	if handlers[1]["handler"] != "vibewarden_slow_request" {
		t.Errorf("handlers[1].handler = %q, want vibewarden_slow_request", handlers[1]["handler"])
	}
	if handlers[len(handlers)-1]["handler"] != "reverse_proxy" {
		t.Errorf("last: want reverse_proxy, got %q", handlers[len(handlers)-1]["handler"])
	}
}

// TestBuildCatchAllHandlers_SlowRequestOmittedWhenDisabled verifies that a
// disabled block keeps the timing code out of the request path entirely.
func TestBuildCatchAllHandlers_SlowRequestOmittedWhenDisabled(t *testing.T) {
	cfg := &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
	}

	handlers, err := buildCatchAllHandlers(cfg)
	if err != nil {
		t.Fatalf("buildCatchAllHandlers() unexpected error: %v", err)
	}
	for i, h := range handlers {
		if h["handler"] == "vibewarden_slow_request" {
			t.Errorf("handlers[%d] is vibewarden_slow_request, want it omitted when disabled", i)
		}
	}
}

// TestBuildUserHeaderStripHandler_WildcardPattern verifies that
// buildUserHeaderStripHandler emits a single Caddy suffix-wildcard delete pattern
// ("x-user-*") so that ALL X-User-* headers are stripped, including
// X-User-Name which was previously missing from the hardcoded list.
//
// The pattern uses Caddy's glob syntax (strings.HasSuffix(fieldName, "*")),
// NOT tilde-prefix regex notation. Tilde patterns fall through to the default
// case in Caddy's header-ops loop and call hdr.Del("~^x-user-") — a no-op
// because no header has that literal name.
//
// Regression test for #1264 (Part A).
func TestBuildUserHeaderStripHandler_WildcardPattern(t *testing.T) {
	h := buildUserHeaderStripHandler()

	if h["handler"] != "headers" {
		t.Fatalf("handler = %q, want %q", h["handler"], "headers")
	}
	req, ok := h["request"].(map[string]any)
	if !ok {
		t.Fatal("request field is not a map")
	}
	del, ok := req["delete"].([]string)
	if !ok {
		t.Fatalf("delete field is not []string, got %T", req["delete"])
	}
	if len(del) != 1 {
		t.Fatalf("delete has %d entries, want 1 (wildcard pattern)", len(del))
	}
	// Must be Caddy suffix-wildcard glob, NOT a tilde-prefix regex pattern.
	// "~^x-user-" is silently a no-op in Caddy's headers module.
	const wantPattern = "x-user-*"
	if del[0] != wantPattern {
		t.Errorf("delete[0] = %q, want %q (NOTE: tilde-prefix regex patterns are not supported by Caddy headers module)", del[0], wantPattern)
	}
}

// TestApplyAutomaticHTTPS verifies the automatic_https field is set correctly
// for each TLS provider combination.
func TestApplyAutomaticHTTPS(t *testing.T) {
	tests := []struct {
		name        string
		tls         ports.TLSConfig
		wantKey     string
		wantAbsent  bool
		wantDisable bool
		wantNoRedir bool
	}{
		{
			name:        "TLS disabled — automatic_https disable=true",
			tls:         ports.TLSConfig{Enabled: false},
			wantKey:     "automatic_https",
			wantDisable: true,
		},
		{
			name: "ACME (letsencrypt) — no automatic_https key",
			tls: ports.TLSConfig{
				Enabled:  true,
				Provider: ports.TLSProviderLetsEncrypt,
				Domain:   "example.com",
			},
			wantAbsent: true,
		},
		{
			name: "self-signed — disable_redirects=true",
			tls: ports.TLSConfig{
				Enabled:  true,
				Provider: ports.TLSProviderSelfSigned,
			},
			wantKey:     "automatic_https",
			wantNoRedir: true,
		},
		{
			name: "external — disable_redirects=true",
			tls: ports.TLSConfig{
				Enabled:  true,
				Provider: ports.TLSProviderExternal,
				CertPath: "/etc/cert.pem",
				KeyPath:  "/etc/key.pem",
			},
			wantKey:     "automatic_https",
			wantNoRedir: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := map[string]any{}
			applyAutomaticHTTPS(server, tt.tls)

			val, present := server["automatic_https"]
			if tt.wantAbsent {
				if present {
					t.Errorf("automatic_https should be absent, but got %v", val)
				}
				return
			}
			if !present {
				t.Fatal("automatic_https key not set")
			}
			m, ok := val.(map[string]any)
			if !ok {
				t.Fatalf("automatic_https is not a map: %T", val)
			}
			if tt.wantDisable {
				if m["disable"] != true {
					t.Errorf("automatic_https.disable = %v, want true", m["disable"])
				}
			}
			if tt.wantNoRedir {
				if m["disable_redirects"] != true {
					t.Errorf("automatic_https.disable_redirects = %v, want true", m["disable_redirects"])
				}
			}
		})
	}
}

// TestAssembleTopLevelConfig_StoragePath verifies the storage field is set at the
// top level when TLS.StoragePath is configured, and absent when it is not.
func TestAssembleTopLevelConfig_StoragePath(t *testing.T) {
	apps := map[string]any{"http": map[string]any{}}

	t.Run("without storage path", func(t *testing.T) {
		cfg := &ports.ProxyConfig{
			ListenAddr:   "127.0.0.1:8080",
			UpstreamAddr: "127.0.0.1:3000",
			TLS:          ports.TLSConfig{Enabled: false},
		}
		result, err := assembleTopLevelConfig(cfg, apps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := result["storage"]; ok {
			t.Error("storage key should not be present when StoragePath is empty")
		}
	})

	t.Run("with storage path", func(t *testing.T) {
		cfg := &ports.ProxyConfig{
			ListenAddr:   "0.0.0.0:443",
			UpstreamAddr: "127.0.0.1:3000",
			TLS: ports.TLSConfig{
				Enabled:     true,
				Provider:    ports.TLSProviderSelfSigned,
				StoragePath: "/var/lib/vibewarden/certs",
			},
		}
		result, err := assembleTopLevelConfig(cfg, apps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		storage, ok := result["storage"].(map[string]any)
		if !ok {
			t.Fatal("storage key not found or not a map")
		}
		if storage["module"] != "file_system" {
			t.Errorf("storage.module = %v, want file_system", storage["module"])
		}
		if storage["root"] != "/var/lib/vibewarden/certs" {
			t.Errorf("storage.root = %v, want /var/lib/vibewarden/certs", storage["root"])
		}
	})
}

// TestApplyServerTimeouts verifies the three ways a timeout reaches the Caddy
// server map: a positive duration is emitted in nanoseconds, zero omits the key
// (Caddy's own default applies), and ports.TimeoutDisabled is emitted as -1 so
// Caddy does not substitute its default for a key it would otherwise see as
// missing.
func TestApplyServerTimeouts(t *testing.T) {
	keys := []string{"read_timeout", "write_timeout", "idle_timeout",
		"read_header_timeout", "read_idle_timeout", "write_idle_timeout"}

	t.Run("zero values — no fields set", func(t *testing.T) {
		server := map[string]any{}
		applyServerTimeouts(server, ports.ServerTimeoutsConfig{})
		for _, k := range keys {
			if _, ok := server[k]; ok {
				t.Errorf("%s should not be set for zero value", k)
			}
		}
	})

	t.Run("non-zero values — all fields set", func(t *testing.T) {
		server := map[string]any{}
		cfg := ports.ServerTimeoutsConfig{
			ReadTimeout:       5 * time.Second,
			WriteTimeout:      10 * time.Second,
			IdleTimeout:       60 * time.Second,
			ReadHeaderTimeout: 15 * time.Second,
			ReadIdleTimeout:   20 * time.Second,
			WriteIdleTimeout:  25 * time.Second,
		}
		applyServerTimeouts(server, cfg)
		want := map[string]int64{
			"read_timeout":        int64(5 * time.Second),
			"write_timeout":       int64(10 * time.Second),
			"idle_timeout":        int64(60 * time.Second),
			"read_header_timeout": int64(15 * time.Second),
			"read_idle_timeout":   int64(20 * time.Second),
			"write_idle_timeout":  int64(25 * time.Second),
		}
		for k, v := range want {
			if server[k] != v {
				t.Errorf("%s = %v, want %v", k, server[k], v)
			}
		}
	})

	t.Run("disabled values — emitted as -1", func(t *testing.T) {
		server := map[string]any{}
		off := ports.TimeoutDisabled
		applyServerTimeouts(server, ports.ServerTimeoutsConfig{
			ReadTimeout: off, WriteTimeout: off, IdleTimeout: off,
			ReadHeaderTimeout: off, ReadIdleTimeout: off, WriteIdleTimeout: off,
		})
		for _, k := range keys {
			if server[k] != int64(-1) {
				t.Errorf("%s = %v, want -1", k, server[k])
			}
		}
	})
}

// TestApplyMaxHeaderBytes verifies the header cap is emitted only when set.
func TestApplyMaxHeaderBytes(t *testing.T) {
	for _, in := range []int{0, -1} {
		server := map[string]any{}
		applyMaxHeaderBytes(server, in)
		if _, ok := server["max_header_bytes"]; ok {
			t.Errorf("max_header_bytes should be absent for %d", in)
		}
	}
	server := map[string]any{}
	applyMaxHeaderBytes(server, 65536)
	if server["max_header_bytes"] != 65536 {
		t.Errorf("max_header_bytes = %v, want 65536", server["max_header_bytes"])
	}
}

// TestApplyConnectionLimit verifies the emitted listener_wrappers list: the
// wrapper is absent when the cap is disabled, and when it is enabled the
// explicit {"wrapper": "tls"} placeholder is present and LAST. Ordering is the
// load-bearing assertion — without the trailing tls entry Caddy prepends the
// placeholder itself and the cap silently moves to after the TLS handshake.
func TestApplyConnectionLimit(t *testing.T) {
	t.Run("zero — no listener_wrappers", func(t *testing.T) {
		server := map[string]any{}
		applyConnectionLimit(server, 0)
		if _, ok := server["listener_wrappers"]; ok {
			t.Error("listener_wrappers should not be set when max_connections is 0")
		}
	})

	t.Run("negative — no listener_wrappers", func(t *testing.T) {
		server := map[string]any{}
		applyConnectionLimit(server, -1)
		if _, ok := server["listener_wrappers"]; ok {
			t.Error("listener_wrappers should not be set for a negative max_connections")
		}
	})

	t.Run("positive — conn limit first, tls last", func(t *testing.T) {
		server := map[string]any{}
		applyConnectionLimit(server, 250)

		wrappers, ok := server["listener_wrappers"].([]map[string]any)
		if !ok {
			t.Fatalf("listener_wrappers = %T, want []map[string]any", server["listener_wrappers"])
		}
		if len(wrappers) != 2 {
			t.Fatalf("len(listener_wrappers) = %d, want 2", len(wrappers))
		}
		if wrappers[0]["wrapper"] != "vibewarden_conn_limit" {
			t.Errorf("listener_wrappers[0].wrapper = %v, want vibewarden_conn_limit", wrappers[0]["wrapper"])
		}
		if wrappers[0]["max_connections"] != 250 {
			t.Errorf("listener_wrappers[0].max_connections = %v, want 250", wrappers[0]["max_connections"])
		}
		if wrappers[len(wrappers)-1]["wrapper"] != "tls" {
			t.Errorf("last listener_wrapper = %v, want tls — the cap must run before TLS termination",
				wrappers[len(wrappers)-1]["wrapper"])
		}
	})
}

// TestBuildMainServer_ConnectionLimit verifies the cap reaches the main server
// map through the normal build path.
func TestBuildMainServer_ConnectionLimit(t *testing.T) {
	t.Run("enabled", func(t *testing.T) {
		cfg := &ports.ProxyConfig{
			ListenAddr:     "127.0.0.1:8443",
			UpstreamAddr:   "127.0.0.1:3000",
			MaxConnections: 1000,
		}
		server := buildMainServer(cfg, nil)
		wrappers, ok := server["listener_wrappers"].([]map[string]any)
		if !ok {
			t.Fatalf("listener_wrappers missing from main server: %#v", server["listener_wrappers"])
		}
		if wrappers[0]["max_connections"] != 1000 {
			t.Errorf("max_connections = %v, want 1000", wrappers[0]["max_connections"])
		}
	})

	t.Run("disabled", func(t *testing.T) {
		cfg := &ports.ProxyConfig{
			ListenAddr:     "127.0.0.1:8443",
			UpstreamAddr:   "127.0.0.1:3000",
			MaxConnections: 0,
		}
		server := buildMainServer(cfg, nil)
		if _, ok := server["listener_wrappers"]; ok {
			t.Error("listener_wrappers set although max_connections is 0")
		}
	})
}

// TestBuildHTTPRedirectServer_ConnectionLimit verifies the port-80 redirect
// listener is capped too — it is publicly reachable under the self-signed and
// external TLS providers.
func TestBuildHTTPRedirectServer_ConnectionLimit(t *testing.T) {
	server := buildHTTPRedirectServer(500)
	wrappers, ok := server["listener_wrappers"].([]map[string]any)
	if !ok {
		t.Fatalf("listener_wrappers missing from redirect server: %#v", server["listener_wrappers"])
	}
	if wrappers[0]["max_connections"] != 500 {
		t.Errorf("max_connections = %v, want 500", wrappers[0]["max_connections"])
	}
	if wrappers[len(wrappers)-1]["wrapper"] != "tls" {
		t.Errorf("last listener_wrapper = %v, want tls", wrappers[len(wrappers)-1]["wrapper"])
	}

	uncapped := buildHTTPRedirectServer(0)
	if _, ok := uncapped["listener_wrappers"]; ok {
		t.Error("listener_wrappers set on redirect server although max_connections is 0")
	}
}

// TestAssembleTopLevelConfig_DisablesConfigAutosave asserts the emitted Caddy
// JSON switches off config persistence.
//
// Caddy otherwise writes every loaded config to $HOME/.config/caddy/autosave.json
// on each Load. VibeWarden never resumes from it, nothing reads it back, and the
// JSON embeds the admin token in plaintext — so the file is a secret leak and a
// rootfs write that defeats the documented `read_only: true` recipe (ADR-117 §4).
func TestAssembleTopLevelConfig_DisablesConfigAutosave(t *testing.T) {
	cfg := &ports.ProxyConfig{
		ListenAddr:   "127.0.0.1:8080",
		UpstreamAddr: "127.0.0.1:3000",
	}

	result, err := assembleTopLevelConfig(cfg, map[string]any{"http": map[string]any{}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	admin, ok := result["admin"].(map[string]any)
	if !ok {
		t.Fatalf("admin key not found or not a map: %#v", result["admin"])
	}
	adminConfig, ok := admin["config"].(map[string]any)
	if !ok {
		t.Fatalf("admin.config not found or not a map: %#v", admin["config"])
	}
	if persist, ok := adminConfig["persist"].(bool); !ok || persist {
		t.Errorf("admin.config.persist = %v, want false", adminConfig["persist"])
	}
}
