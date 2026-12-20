package events

import (
	"regexp"
	"strings"
	"testing"
)

// eventTypePattern mirrors the event_type pattern in schema/v1/event.json.
var eventTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

func TestNewRequestSlow_Envelope(t *testing.T) {
	tests := []struct {
		name            string
		params          SlowRequestParams
		wantResourceTyp ResourceType
		wantResourcePat string
		wantTriggeredBy string
		wantSummaryPart string
	}{
		{
			name: "inbound",
			params: SlowRequestParams{
				Scope:            SlowScopeInbound,
				Method:           "GET",
				Path:             "/api/export",
				DurationSeconds:  7.412,
				ThresholdSeconds: 5,
				RequestID:        "req-123",
				TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
			},
			wantResourceTyp: ResourceTypeHTTPEndpoint,
			wantResourcePat: "/api/export",
			wantTriggeredBy: "slow_request_handler",
			wantSummaryPart: "Slow inbound request: GET /api/export took 7.412s, over the 5.000s threshold",
		},
		{
			name: "egress",
			params: SlowRequestParams{
				Scope:            SlowScopeEgress,
				Method:           "POST",
				Route:            "openai",
				DurationSeconds:  62.1,
				ThresholdSeconds: 60,
				TraceID:          "4bf92f3577b34da6a3ce929d0e0e4736",
			},
			wantResourceTyp: ResourceTypeEgressRoute,
			wantResourcePat: "openai",
			wantTriggeredBy: "egress_proxy",
			wantSummaryPart: `Slow egress request: POST via route "openai" took 62.100s, over the 60.000s threshold`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := NewRequestSlow(tt.params)

			if ev.SchemaVersion != SchemaVersion {
				t.Errorf("SchemaVersion = %q, want %q", ev.SchemaVersion, SchemaVersion)
			}
			if ev.EventType != EventTypeRequestSlow {
				t.Errorf("EventType = %q, want %q", ev.EventType, EventTypeRequestSlow)
			}
			if !eventTypePattern.MatchString(ev.EventType) {
				t.Errorf("EventType %q does not match the schema pattern", ev.EventType)
			}
			if ev.Severity != SeverityMedium {
				t.Errorf("Severity = %q, want %q", ev.Severity, SeverityMedium)
			}
			if ev.Category != CategoryNetwork {
				t.Errorf("Category = %q, want %q", ev.Category, CategoryNetwork)
			}
			if ev.Outcome != "" {
				t.Errorf("Outcome = %q, want empty (observation, not a decision)", ev.Outcome)
			}
			if ev.Actor.Type != ActorTypeSystem {
				t.Errorf("Actor.Type = %q, want %q", ev.Actor.Type, ActorTypeSystem)
			}
			if ev.Resource.Type != tt.wantResourceTyp {
				t.Errorf("Resource.Type = %q, want %q", ev.Resource.Type, tt.wantResourceTyp)
			}
			if ev.Resource.Path != tt.wantResourcePat {
				t.Errorf("Resource.Path = %q, want %q", ev.Resource.Path, tt.wantResourcePat)
			}
			if ev.Resource.Method != tt.params.Method {
				t.Errorf("Resource.Method = %q, want %q", ev.Resource.Method, tt.params.Method)
			}
			if ev.TriggeredBy != tt.wantTriggeredBy {
				t.Errorf("TriggeredBy = %q, want %q", ev.TriggeredBy, tt.wantTriggeredBy)
			}
			if ev.RequestID != tt.params.RequestID {
				t.Errorf("RequestID = %q, want %q", ev.RequestID, tt.params.RequestID)
			}
			if ev.TraceID != tt.params.TraceID {
				t.Errorf("TraceID = %q, want %q", ev.TraceID, tt.params.TraceID)
			}
			if ev.AISummary != tt.wantSummaryPart {
				t.Errorf("AISummary = %q, want %q", ev.AISummary, tt.wantSummaryPart)
			}
			if len([]rune(ev.AISummary)) > maxAISummaryLen {
				t.Errorf("AISummary is %d runes, want <= %d", len([]rune(ev.AISummary)), maxAISummaryLen)
			}
			if ev.Timestamp.IsZero() {
				t.Error("Timestamp is zero")
			}
			if ev.Timestamp.Location().String() != "UTC" {
				t.Errorf("Timestamp location = %q, want UTC", ev.Timestamp.Location())
			}
		})
	}
}

func TestNewRequestSlow_PayloadAlwaysCarriesAllSixKeys(t *testing.T) {
	tests := []struct {
		name   string
		params SlowRequestParams
		want   map[string]any
	}{
		{
			name: "inbound leaves route empty",
			params: SlowRequestParams{
				Scope: SlowScopeInbound, Method: "GET", Path: "/slow",
				DurationSeconds: 6, ThresholdSeconds: 5,
			},
			want: map[string]any{
				"scope": SlowScopeInbound, "method": "GET", "path": "/slow", "route": "",
				"duration_seconds": 6.0, "threshold_seconds": 5.0,
			},
		},
		{
			name: "egress leaves path empty",
			params: SlowRequestParams{
				Scope: SlowScopeEgress, Method: "POST", Route: "openai",
				DurationSeconds: 61, ThresholdSeconds: 60,
			},
			want: map[string]any{
				"scope": SlowScopeEgress, "method": "POST", "path": "", "route": "openai",
				"duration_seconds": 61.0, "threshold_seconds": 60.0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := NewRequestSlow(tt.params).Payload

			if len(payload) != len(tt.want) {
				t.Errorf("payload has %d keys, want %d: %v", len(payload), len(tt.want), payload)
			}
			for key, want := range tt.want {
				got, ok := payload[key]
				if !ok {
					t.Errorf("payload is missing key %q", key)
					continue
				}
				if got != want {
					t.Errorf("payload[%q] = %#v, want %#v", key, got, want)
				}
			}

			// request_id and trace_id ride in the envelope only: payload
			// additionalProperties is false in the v1 schema.
			for _, forbidden := range []string{"request_id", "trace_id"} {
				if _, ok := payload[forbidden]; ok {
					t.Errorf("payload must not contain %q — it belongs in the envelope", forbidden)
				}
			}
		})
	}
}

func TestNewRequestSlow_SummaryIsTruncated(t *testing.T) {
	ev := NewRequestSlow(SlowRequestParams{
		Scope:            SlowScopeInbound,
		Method:           "GET",
		Path:             "/" + strings.Repeat("a", 500),
		DurationSeconds:  6,
		ThresholdSeconds: 5,
	})

	got := len([]rune(ev.AISummary))
	if got > maxAISummaryLen {
		t.Errorf("AISummary is %d runes, want <= %d", got, maxAISummaryLen)
	}
	if !strings.HasSuffix(ev.AISummary, "…") {
		t.Errorf("truncated AISummary should end with an ellipsis, got %q", ev.AISummary)
	}
}
