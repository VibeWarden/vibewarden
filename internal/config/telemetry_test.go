package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateSlowRequest(t *testing.T) {
	tests := []struct {
		name        string
		slowRequest SlowRequestConfig
		wantErrs    int
		errContains string
	}{
		{
			name:        "empty block is valid",
			slowRequest: SlowRequestConfig{},
		},
		{
			name:        "default block is valid",
			slowRequest: SlowRequestConfig{Enabled: true, Threshold: "5s"},
		},
		{
			name: "sub-second threshold is valid",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "500ms",
			},
		},
		{
			name: "path and route overrides are valid together",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{
					{Path: "/api/export", Threshold: "30s"},
					{Route: "openai", Threshold: "60s"},
				},
			},
		},
		{
			name:        "unparsable threshold fails",
			slowRequest: SlowRequestConfig{Enabled: true, Threshold: "5x"},
			wantErrs:    1,
			errContains: `telemetry.slow_request.threshold: invalid duration "5x"`,
		},
		{
			name:        "zero threshold fails",
			slowRequest: SlowRequestConfig{Enabled: true, Threshold: "0s"},
			wantErrs:    1,
			errContains: "telemetry.slow_request.threshold: must be > 0",
		},
		{
			name:        "negative threshold fails",
			slowRequest: SlowRequestConfig{Enabled: true, Threshold: "-1s"},
			wantErrs:    1,
			errContains: "telemetry.slow_request.threshold: must be > 0",
		},
		{
			name:        "a disabled block is still validated",
			slowRequest: SlowRequestConfig{Enabled: false, Threshold: "nope"},
			wantErrs:    1,
			errContains: `telemetry.slow_request.threshold: invalid duration "nope"`,
		},
		{
			name: "override with neither path nor route fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Threshold: "30s"}},
			},
			wantErrs:    1,
			errContains: "telemetry.slow_request.overrides[0]: exactly one of path, route is required",
		},
		{
			name: "override with both path and route fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Path: "/a", Route: "openai", Threshold: "30s"}},
			},
			wantErrs:    1,
			errContains: "not both",
		},
		{
			name: "override with no threshold fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Path: "/a"}},
			},
			wantErrs:    1,
			errContains: "telemetry.slow_request.overrides[0].threshold: is required",
		},
		{
			name: "override with an unparsable threshold fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Route: "openai", Threshold: "1 minute"}},
			},
			wantErrs:    1,
			errContains: "telemetry.slow_request.overrides[0].threshold: invalid duration",
		},
		{
			name: "override with a non-positive threshold fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Path: "/a", Threshold: "0"}},
			},
			wantErrs:    1,
			errContains: "telemetry.slow_request.overrides[0].threshold: must be > 0",
		},
		{
			name: "duplicate path fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{
					{Path: "/api", Threshold: "10s"},
					{Path: "/api", Threshold: "20s"},
				},
			},
			wantErrs:    1,
			errContains: `telemetry.slow_request.overrides[1]: duplicate path "/api"`,
		},
		{
			name: "duplicate route fails",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{
					{Route: "openai", Threshold: "10s"},
					{Route: "openai", Threshold: "20s"},
				},
			},
			wantErrs:    1,
			errContains: `telemetry.slow_request.overrides[1]: duplicate route "openai"`,
		},
		{
			name: "a path and a route with the same text are not duplicates",
			slowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{
					{Path: "openai", Threshold: "10s"},
					{Route: "openai", Threshold: "20s"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := validateSlowRequest(tt.slowRequest)
			if len(errs) != tt.wantErrs {
				t.Fatalf("validateSlowRequest() returned %d errors %v, want %d", len(errs), errs, tt.wantErrs)
			}
			if tt.errContains != "" && !strings.Contains(strings.Join(errs, "; "), tt.errContains) {
				t.Errorf("errors %v do not contain %q", errs, tt.errContains)
			}
		})
	}
}

// TestValidate_SurfacesSlowRequestError proves validateSlowRequest is wired into
// Config.Validate, so vibew validate / vibew bundle reject a bad threshold
// instead of silently falling back to detection-off at wiring time.
func TestValidate_SurfacesSlowRequestError(t *testing.T) {
	c := &Config{
		Telemetry: TelemetryConfig{
			Enabled:     true,
			SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "5x"},
		},
	}

	err := c.Validate()
	if err == nil {
		t.Fatal("Validate() returned nil, want an error for an invalid slow_request threshold")
	}
	if !strings.Contains(err.Error(), "telemetry.slow_request.threshold") {
		t.Errorf("Validate() error = %q, want it to name telemetry.slow_request.threshold", err.Error())
	}
}

// TestLoad_SlowRequestDefaults verifies that the documented defaults land when
// the config file carries no telemetry.slow_request block at all.
func TestLoad_SlowRequestDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vibewarden.yaml")
	content := "server:\n  port: 8443\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := LoadRaw(path)
	if err != nil {
		t.Fatalf("LoadRaw() error = %v", err)
	}

	sr := cfg.Telemetry.SlowRequest
	if !sr.Enabled {
		t.Error("telemetry.slow_request.enabled = false, want true by default")
	}
	if sr.Threshold != "5s" {
		t.Errorf("telemetry.slow_request.threshold = %q, want %q", sr.Threshold, "5s")
	}
	if len(sr.Overrides) != 0 {
		t.Errorf("telemetry.slow_request.overrides = %v, want empty", sr.Overrides)
	}
}

// TestLoad_SlowRequestOverridesParse verifies the single overrides list maps to
// both the path and the route form.
func TestLoad_SlowRequestOverridesParse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vibewarden.yaml")
	content := `telemetry:
  slow_request:
    enabled: true
    threshold: "2s"
    overrides:
      - path: "/api/export"
        threshold: "30s"
      - route: "openai"
        threshold: "60s"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := LoadRaw(path)
	if err != nil {
		t.Fatalf("LoadRaw() error = %v", err)
	}

	sr := cfg.Telemetry.SlowRequest
	if sr.Threshold != "2s" {
		t.Errorf("threshold = %q, want %q", sr.Threshold, "2s")
	}
	if len(sr.Overrides) != 2 {
		t.Fatalf("overrides = %v, want 2 entries", sr.Overrides)
	}
	if sr.Overrides[0].Path != "/api/export" || sr.Overrides[0].Threshold != "30s" {
		t.Errorf("overrides[0] = %+v, want {Path:/api/export Threshold:30s}", sr.Overrides[0])
	}
	if sr.Overrides[1].Route != "openai" || sr.Overrides[1].Threshold != "60s" {
		t.Errorf("overrides[1] = %+v, want {Route:openai Threshold:60s}", sr.Overrides[1])
	}
}

// TestMigrateLegacyMetrics_LeavesSlowRequestIntact guards the interaction the
// ADR calls out: the legacy metrics: migration assigns only Enabled,
// PathPatterns and Prometheus.Enabled, so it must not clobber slow_request.
func TestMigrateLegacyMetrics_LeavesSlowRequestIntact(t *testing.T) {
	cfg := &Config{
		Metrics: MetricsConfig{
			Enabled:      true,
			PathPatterns: []string{"/users/:id"},
		},
		Telemetry: TelemetryConfig{
			Enabled: true,
			SlowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{{Route: "openai", Threshold: "60s"}},
			},
		},
	}

	MigrateLegacyMetrics(cfg, slog.New(slog.DiscardHandler))

	sr := cfg.Telemetry.SlowRequest
	if !sr.Enabled || sr.Threshold != "5s" || len(sr.Overrides) != 1 {
		t.Errorf("MigrateLegacyMetrics clobbered slow_request: %+v", sr)
	}
	// Sanity: the migration did run.
	if len(cfg.Telemetry.PathPatterns) != 1 {
		t.Errorf("MigrateLegacyMetrics did not migrate path patterns: %+v", cfg.Telemetry.PathPatterns)
	}
}
