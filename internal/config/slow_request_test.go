package config

import (
	"log/slog"
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/ports"
)

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestBuildSlowRequestPortsConfig(t *testing.T) {
	tests := []struct {
		name      string
		telemetry TelemetryConfig
		want      ports.SlowRequestConfig
	}{
		{
			name: "defaults",
			telemetry: TelemetryConfig{
				Enabled:     true,
				SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "5s"},
			},
			want: ports.SlowRequestConfig{Enabled: true, Threshold: 5 * time.Second},
		},
		{
			name: "sub-second threshold",
			telemetry: TelemetryConfig{
				Enabled:     true,
				SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "500ms"},
			},
			want: ports.SlowRequestConfig{Enabled: true, Threshold: 500 * time.Millisecond},
		},
		{
			name: "overrides split into typed slices",
			telemetry: TelemetryConfig{
				Enabled: true,
				SlowRequest: SlowRequestConfig{
					Enabled:   true,
					Threshold: "5s",
					Overrides: []SlowRequestOverrideConfig{
						{Path: "/api/export", Threshold: "30s"},
						{Route: "openai", Threshold: "60s"},
						{Path: "/stream", Threshold: "1h"},
					},
				},
			},
			want: ports.SlowRequestConfig{
				Enabled:   true,
				Threshold: 5 * time.Second,
				PathOverrides: []ports.SlowRequestPathOverride{
					{Path: "/api/export", Threshold: 30 * time.Second},
					{Path: "/stream", Threshold: time.Hour},
				},
				RouteOverrides: []ports.SlowRequestRouteOverride{
					{Route: "openai", Threshold: time.Minute},
				},
			},
		},
		{
			name: "slow_request disabled yields the zero value",
			telemetry: TelemetryConfig{
				Enabled:     true,
				SlowRequest: SlowRequestConfig{Enabled: false, Threshold: "5s"},
			},
			want: ports.SlowRequestConfig{},
		},
		{
			name: "telemetry disabled silences it too",
			telemetry: TelemetryConfig{
				Enabled:     false,
				SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "5s"},
			},
			want: ports.SlowRequestConfig{},
		},
		{
			name: "unparsable threshold falls back to disabled",
			telemetry: TelemetryConfig{
				Enabled:     true,
				SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "5x"},
			},
			want: ports.SlowRequestConfig{},
		},
		{
			name: "non-positive threshold falls back to disabled",
			telemetry: TelemetryConfig{
				Enabled:     true,
				SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "0s"},
			},
			want: ports.SlowRequestConfig{},
		},
		{
			name: "a bad override is skipped, the rest survive",
			telemetry: TelemetryConfig{
				Enabled: true,
				SlowRequest: SlowRequestConfig{
					Enabled:   true,
					Threshold: "5s",
					Overrides: []SlowRequestOverrideConfig{
						{Path: "/bad", Threshold: "nope"},
						{Path: "/good", Threshold: "10s"},
						{Path: "/both", Route: "both", Threshold: "10s"},
					},
				},
			},
			want: ports.SlowRequestConfig{
				Enabled:   true,
				Threshold: 5 * time.Second,
				PathOverrides: []ports.SlowRequestPathOverride{
					{Path: "/good", Threshold: 10 * time.Second},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildSlowRequestPortsConfig(&Config{Telemetry: tt.telemetry}, discardLogger())

			if got.Enabled != tt.want.Enabled {
				t.Errorf("Enabled = %v, want %v", got.Enabled, tt.want.Enabled)
			}
			if got.Threshold != tt.want.Threshold {
				t.Errorf("Threshold = %v, want %v", got.Threshold, tt.want.Threshold)
			}
			if len(got.PathOverrides) != len(tt.want.PathOverrides) {
				t.Fatalf("PathOverrides = %+v, want %+v", got.PathOverrides, tt.want.PathOverrides)
			}
			for i := range tt.want.PathOverrides {
				if got.PathOverrides[i] != tt.want.PathOverrides[i] {
					t.Errorf("PathOverrides[%d] = %+v, want %+v", i, got.PathOverrides[i], tt.want.PathOverrides[i])
				}
			}
			if len(got.RouteOverrides) != len(tt.want.RouteOverrides) {
				t.Fatalf("RouteOverrides = %+v, want %+v", got.RouteOverrides, tt.want.RouteOverrides)
			}
			for i := range tt.want.RouteOverrides {
				if got.RouteOverrides[i] != tt.want.RouteOverrides[i] {
					t.Errorf("RouteOverrides[%d] = %+v, want %+v", i, got.RouteOverrides[i], tt.want.RouteOverrides[i])
				}
			}
		})
	}
}

func TestBuildSlowRequestThresholds(t *testing.T) {
	cfg := &Config{
		Telemetry: TelemetryConfig{
			Enabled: true,
			SlowRequest: SlowRequestConfig{
				Enabled:   true,
				Threshold: "5s",
				Overrides: []SlowRequestOverrideConfig{
					{Path: "/api/export", Threshold: "30s"},
					{Route: "openai", Threshold: "60s"},
				},
			},
		},
	}

	th := BuildSlowRequestThresholds(cfg, discardLogger())

	if v := th.EvaluateRoute("openai", 59*time.Second); v.Slow {
		t.Errorf("59s on openai should not be slow under a 60s override: %+v", v)
	}
	if v := th.EvaluateRoute("stripe", 6*time.Second); !v.Slow {
		t.Errorf("6s on stripe should be slow under the 5s global: %+v", v)
	}
	if v := th.EvaluatePath("/api/export/csv", 20*time.Second); v.Slow {
		t.Errorf("20s on /api/export should not be slow under a 30s override: %+v", v)
	}
}

func TestBuildSlowRequestThresholds_DisabledIsZeroValue(t *testing.T) {
	cfg := &Config{
		Telemetry: TelemetryConfig{
			Enabled:     true,
			SlowRequest: SlowRequestConfig{Enabled: false, Threshold: "5s"},
		},
	}

	th := BuildSlowRequestThresholds(cfg, discardLogger())

	if v := th.EvaluatePath("/anything", time.Hour); v.Slow {
		t.Errorf("disabled config reported slow: %+v", v)
	}
	if v := th.EvaluateRoute("anything", time.Hour); v.Slow {
		t.Errorf("disabled config reported slow: %+v", v)
	}
}

func TestBuildSlowRequestPortsConfig_NilLoggerDoesNotPanic(t *testing.T) {
	cfg := &Config{
		Telemetry: TelemetryConfig{
			Enabled:     true,
			SlowRequest: SlowRequestConfig{Enabled: true, Threshold: "oops"},
		},
	}

	if got := BuildSlowRequestPortsConfig(cfg, nil); got.Enabled {
		t.Errorf("BuildSlowRequestPortsConfig() = %+v, want disabled", got)
	}
}
