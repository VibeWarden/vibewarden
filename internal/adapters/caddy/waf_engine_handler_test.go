package caddy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gocaddy "github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	domainwaf "github.com/vibewarden/vibewarden/internal/domain/waf"
)

// ---------------------------------------------------------------------------
// CaddyModule metadata
// ---------------------------------------------------------------------------

func TestWAFEngineHandler_CaddyModule(t *testing.T) {
	info := WAFEngineHandler{}.CaddyModule()

	if info.ID != "http.handlers.vibewarden_waf_engine" {
		t.Errorf("CaddyModule().ID = %q, want %q", info.ID, "http.handlers.vibewarden_waf_engine")
	}
	if info.New == nil {
		t.Fatal("CaddyModule().New is nil")
	}
	mod := info.New()
	if _, ok := mod.(*WAFEngineHandler); !ok {
		t.Errorf("CaddyModule().New() returned %T, want *WAFEngineHandler", mod)
	}
}

// ---------------------------------------------------------------------------
// Interface guards
// ---------------------------------------------------------------------------

func TestWAFEngineHandler_InterfaceGuards(t *testing.T) {
	var _ gocaddy.Provisioner = (*WAFEngineHandler)(nil)
	var _ caddyhttp.MiddlewareHandler = (*WAFEngineHandler)(nil)
}

// ---------------------------------------------------------------------------
// buildEnabledRules
// ---------------------------------------------------------------------------

func TestBuildEnabledRules_AllEnabled(t *testing.T) {
	cfg := WAFEngineHandlerRulesConfig{
		SQLInjection:  true,
		XSS:           true,
		PathTraversal: true,
		CmdInjection:  true,
	}
	rules, err := buildEnabledRules(cfg)
	if err != nil {
		t.Fatalf("buildEnabledRules: %v", err)
	}
	if len(rules) == 0 {
		t.Error("expected at least one rule when all categories enabled")
	}
}

func TestBuildEnabledRules_AllDisabled_ReturnsAllRules(t *testing.T) {
	// When all categories are disabled the function must still return a
	// non-empty slice so the domain RuleSet invariant is satisfied.
	cfg := WAFEngineHandlerRulesConfig{}
	rules, err := buildEnabledRules(cfg)
	if err != nil {
		t.Fatalf("buildEnabledRules: %v", err)
	}
	if len(rules) == 0 {
		t.Error("expected fallback to all rules when all categories disabled")
	}
}

func TestBuildEnabledRules_SubsetEnabled(t *testing.T) {
	sqlOnly := WAFEngineHandlerRulesConfig{SQLInjection: true}
	rules, err := buildEnabledRules(sqlOnly)
	if err != nil {
		t.Fatalf("buildEnabledRules: %v", err)
	}
	for _, r := range rules {
		if r.Category() != domainwaf.CategorySQLInjection {
			t.Errorf("unexpected category %q in SQLi-only rule set", r.Category())
		}
	}
}

// ---------------------------------------------------------------------------
// buildEnabledCategories
// ---------------------------------------------------------------------------

func TestBuildEnabledCategories_MapsCorrectly(t *testing.T) {
	cfg := WAFEngineHandlerRulesConfig{
		SQLInjection:  true,
		XSS:           false,
		PathTraversal: true,
		CmdInjection:  false,
	}
	cats := buildEnabledCategories(cfg)

	if !cats[domainwaf.CategorySQLInjection] {
		t.Error("sqli should be enabled")
	}
	if cats[domainwaf.CategoryXSS] {
		t.Error("xss should be disabled")
	}
	if !cats[domainwaf.CategoryPathTraversal] {
		t.Error("path_traversal should be enabled")
	}
	if cats[domainwaf.CategoryCommandInjection] {
		t.Error("cmd_injection should be disabled")
	}
}

// ---------------------------------------------------------------------------
// Provision
// ---------------------------------------------------------------------------

func TestWAFEngineHandler_Provision_Succeeds(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "block",
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection:  true,
				XSS:           true,
				PathTraversal: true,
				CmdInjection:  true,
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if h.mw == nil {
		t.Error("Provision did not set mw field")
	}
}

// ---------------------------------------------------------------------------
// ServeHTTP — block and detect modes
// ---------------------------------------------------------------------------

func TestWAFEngineHandler_BlocksAttackInBlockMode(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "block",
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection:  true,
				XSS:           true,
				PathTraversal: true,
				CmdInjection:  true,
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/search?q=1+UNION+SELECT+1,2,3", nil)
	rr := httptest.NewRecorder()

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})
	_ = h.ServeHTTP(rr, req, next)

	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}

func TestWAFEngineHandler_PassesThroughInDetectMode(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "detect",
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection:  true,
				XSS:           true,
				PathTraversal: true,
				CmdInjection:  true,
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/search?q=1+UNION+SELECT+1,2,3", nil)
	rr := httptest.NewRecorder()

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})
	_ = h.ServeHTTP(rr, req, next)

	if rr.Code != http.StatusOK {
		t.Errorf("detect mode: status = %d, want 200", rr.Code)
	}
}

func TestWAFEngineHandler_CleanRequest_Passes(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "block",
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection:  true,
				XSS:           true,
				PathTraversal: true,
				CmdInjection:  true,
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/products?q=laptop", nil)
	rr := httptest.NewRecorder()

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})
	_ = h.ServeHTTP(rr, req, next)

	if rr.Code != http.StatusOK {
		t.Errorf("clean request: status = %d, want 200", rr.Code)
	}
}

func TestWAFEngineHandler_EmptyMode_DefaultsToDetect(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "", // empty — should default to detect (pass-through)
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection: true,
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/search?q=1+UNION+SELECT+1,2,3", nil)
	rr := httptest.NewRecorder()

	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})
	_ = h.ServeHTTP(rr, req, next)

	if rr.Code != http.StatusOK {
		t.Errorf("empty mode defaults to detect (pass-through): status = %d, want 200", rr.Code)
	}
}

// ---------------------------------------------------------------------------
// body_scan — body-only scan exclusions (#1520)
// ---------------------------------------------------------------------------

func TestBuildBodyScanPathRules(t *testing.T) {
	tests := []struct {
		name string
		in   []WAFEngineHandlerBodyScanPathConfig
		want []domainwaf.BodyScanPathRule
	}{
		{
			name: "empty input returns nil",
			in:   nil,
			want: nil,
		},
		{
			name: "rules are copied verbatim",
			in: []WAFEngineHandlerBodyScanPathConfig{
				{Path: "/api/upload", MediaTypes: []string{"multipart/form-data"}},
				{Path: "/api/files/*"},
			},
			want: []domainwaf.BodyScanPathRule{
				{Path: "/api/upload", MediaTypes: []string{"multipart/form-data"}},
				{Path: "/api/files/*"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildBodyScanPathRules(tt.in)
			if len(got) != len(tt.want) {
				t.Fatalf("buildBodyScanPathRules() len = %d, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if got[i].Path != tt.want[i].Path {
					t.Errorf("[%d].Path = %q, want %q", i, got[i].Path, tt.want[i].Path)
				}
				if len(got[i].MediaTypes) != len(tt.want[i].MediaTypes) {
					t.Errorf("[%d].MediaTypes = %v, want %v", i, got[i].MediaTypes, tt.want[i].MediaTypes)
				}
			}
		})
	}
}

// TestWAFEngineHandler_BodyScan_ProvisionFromJSON provisions the handler from
// the same JSON the WAF plugin emits and proves the body-scan exclusion reached
// the middleware: a binary upload whose bytes match cmdi-backtick is forwarded
// to the upstream unchanged in block mode.
func TestWAFEngineHandler_BodyScan_ProvisionFromJSON(t *testing.T) {
	const handlerJSON = `{
		"mode": "block",
		"rules": {"sqli": true, "xss": true, "path_traversal": true, "cmd_injection": true},
		"exempt_paths": [],
		"body_scan": {
			"skip_media_types": ["application/zip"],
			"skip_paths": [{"path": "/api/upload/*", "media_types": ["multipart/form-data"]}]
		}
	}`

	var cfg WAFEngineHandlerConfig
	if err := json.Unmarshal([]byte(handlerJSON), &cfg); err != nil {
		t.Fatalf("unmarshalling handler JSON: %v", err)
	}
	if len(cfg.BodyScan.SkipMediaTypes) != 1 || cfg.BodyScan.SkipMediaTypes[0] != "application/zip" {
		t.Fatalf("body_scan.skip_media_types = %v, want [application/zip]", cfg.BodyScan.SkipMediaTypes)
	}
	if len(cfg.BodyScan.SkipPaths) != 1 || cfg.BodyScan.SkipPaths[0].Path != "/api/upload/*" {
		t.Fatalf("body_scan.skip_paths = %+v, want one entry for /api/upload/*", cfg.BodyScan.SkipPaths)
	}

	h := &WAFEngineHandler{Config: cfg}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	payload := "PK\x03\x04`whoami`\x00"

	tests := []struct {
		name        string
		path        string
		contentType string
		wantStatus  int
	}{
		{
			name:        "exempt media type reaches upstream",
			path:        "/anything",
			contentType: "application/zip",
			wantStatus:  http.StatusOK,
		},
		{
			name:        "exempt path and media type reaches upstream",
			path:        "/api/upload/avatar",
			contentType: "multipart/form-data; boundary=x",
			wantStatus:  http.StatusOK,
		},
		{
			name:        "non-exempt media type is still blocked",
			path:        "/anything",
			contentType: "application/json",
			wantStatus:  http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(payload))
			req.Header.Set("Content-Type", tt.contentType)
			rr := httptest.NewRecorder()

			var upstreamBody string
			next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					return err
				}
				upstreamBody = string(b)
				w.WriteHeader(http.StatusOK)
				return nil
			})
			_ = h.ServeHTTP(rr, req, next)

			if rr.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rr.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusOK && upstreamBody != payload {
				t.Errorf("upstream read %q, want the exact original bytes %q", upstreamBody, payload)
			}
		})
	}
}

// TestWAFEngineHandler_BodyScan_InvalidPatternStillProvisions verifies the
// lenient-runtime contract (ADR-065): an invalid pattern does not stop the
// sidecar from booting, and the middleware falls back to full body scanning.
func TestWAFEngineHandler_BodyScan_InvalidPatternStillProvisions(t *testing.T) {
	h := &WAFEngineHandler{
		Config: WAFEngineHandlerConfig{
			Mode: "block",
			Rules: WAFEngineHandlerRulesConfig{
				SQLInjection:  true,
				XSS:           true,
				PathTraversal: true,
				CmdInjection:  true,
			},
			BodyScan: WAFEngineHandlerBodyScanConfig{
				SkipMediaTypes: []string{"*/*"},
			},
		},
	}
	if err := h.Provision(gocaddy.Context{}); err != nil {
		t.Fatalf("Provision must not fail on an invalid body_scan pattern: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader("`whoami`"))
	req.Header.Set("Content-Type", "application/zip")
	rr := httptest.NewRecorder()
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	})
	_ = h.ServeHTTP(rr, req, next)

	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 — an invalid body_scan config must fail closed", rr.Code)
	}
}
