package latency

import (
	"testing"
	"time"
)

func TestThresholds_EvaluatePath(t *testing.T) {
	paths := []PathThreshold{
		{Prefix: "/api", Threshold: 10 * time.Second},
		{Prefix: "/api/export", Threshold: 30 * time.Second},
		{Prefix: "/never", Threshold: 0},
	}

	th := NewThresholds(5*time.Second, paths, nil)

	tests := []struct {
		name          string
		path          string
		duration      time.Duration
		wantSlow      bool
		wantThreshold time.Duration
	}{
		{"global applies when no prefix matches", "/healthz", 6 * time.Second, true, 5 * time.Second},
		{"global not exceeded", "/healthz", 4 * time.Second, false, 5 * time.Second},
		{"exactly equal to threshold is not slow", "/healthz", 5 * time.Second, false, 5 * time.Second},
		{"shorter prefix wins when it is the only match", "/api/users", 11 * time.Second, true, 10 * time.Second},
		{"shorter prefix not exceeded", "/api/users", 9 * time.Second, false, 10 * time.Second},
		{"longest prefix wins", "/api/export/csv", 20 * time.Second, false, 30 * time.Second},
		{"longest prefix exceeded", "/api/export/csv", 31 * time.Second, true, 30 * time.Second},
		{"zero override never slow", "/never/mind", 48 * time.Hour, false, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := th.EvaluatePath(tt.path, tt.duration)
			if got.Slow != tt.wantSlow {
				t.Errorf("EvaluatePath(%q, %v).Slow = %v, want %v", tt.path, tt.duration, got.Slow, tt.wantSlow)
			}
			if got.Threshold != tt.wantThreshold {
				t.Errorf("EvaluatePath(%q, %v).Threshold = %v, want %v",
					tt.path, tt.duration, got.Threshold, tt.wantThreshold)
			}
		})
	}
}

func TestThresholds_EvaluateRoute(t *testing.T) {
	routes := []RouteThreshold{
		{Route: "openai", Threshold: 60 * time.Second},
		{Route: "disabled", Threshold: -1},
	}

	th := NewThresholds(5*time.Second, nil, routes)

	tests := []struct {
		name          string
		route         string
		duration      time.Duration
		wantSlow      bool
		wantThreshold time.Duration
	}{
		{"exact route match wins", "openai", 61 * time.Second, true, 60 * time.Second},
		{"exact route match under threshold", "openai", 59 * time.Second, false, 60 * time.Second},
		{"route equal to threshold is not slow", "openai", 60 * time.Second, false, 60 * time.Second},
		{"unknown route falls back to global", "stripe", 6 * time.Second, true, 5 * time.Second},
		{"prefix of a configured route does not match", "open", 6 * time.Second, true, 5 * time.Second},
		{"negative override never slow", "disabled", time.Hour, false, -1},
		{"unmatched sentinel falls back to global", "unmatched", 10 * time.Second, true, 5 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := th.EvaluateRoute(tt.route, tt.duration)
			if got.Slow != tt.wantSlow {
				t.Errorf("EvaluateRoute(%q, %v).Slow = %v, want %v", tt.route, tt.duration, got.Slow, tt.wantSlow)
			}
			if got.Threshold != tt.wantThreshold {
				t.Errorf("EvaluateRoute(%q, %v).Threshold = %v, want %v",
					tt.route, tt.duration, got.Threshold, tt.wantThreshold)
			}
		})
	}
}

func TestThresholds_ZeroValueNeverSlow(t *testing.T) {
	var th Thresholds

	if v := th.EvaluatePath("/anything", 24*time.Hour); v.Slow {
		t.Errorf("zero value EvaluatePath reported slow: %+v", v)
	}
	if v := th.EvaluateRoute("anything", 24*time.Hour); v.Slow {
		t.Errorf("zero value EvaluateRoute reported slow: %+v", v)
	}
	if th.Global() != 0 {
		t.Errorf("zero value Global() = %v, want 0", th.Global())
	}
}

func TestNewThresholds_CopiesOverrides(t *testing.T) {
	paths := []PathThreshold{{Prefix: "/api", Threshold: 10 * time.Second}}
	routes := []RouteThreshold{{Route: "openai", Threshold: 60 * time.Second}}

	th := NewThresholds(5*time.Second, paths, routes)

	paths[0].Threshold = time.Nanosecond
	routes[0].Threshold = time.Nanosecond

	if v := th.EvaluatePath("/api/x", 9*time.Second); v.Threshold != 10*time.Second {
		t.Errorf("path override was aliased: Threshold = %v, want 10s", v.Threshold)
	}
	if v := th.EvaluateRoute("openai", time.Second); v.Threshold != 60*time.Second {
		t.Errorf("route override was aliased: Threshold = %v, want 60s", v.Threshold)
	}
}

func TestThresholds_GlobalDisabled(t *testing.T) {
	th := NewThresholds(0, []PathThreshold{{Prefix: "/slow", Threshold: time.Second}}, nil)

	if v := th.EvaluatePath("/other", time.Hour); v.Slow {
		t.Errorf("non-positive global reported slow: %+v", v)
	}
	if v := th.EvaluatePath("/slow/x", 2*time.Second); !v.Slow {
		t.Errorf("override should still apply when global is disabled: %+v", v)
	}
}
