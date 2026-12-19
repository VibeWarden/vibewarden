package templates_test

import (
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/config/templates"
)

// TestOtelCollectorConfig_NoDoubleNamespace verifies that the OTel Collector
// Prometheus exporter config does not include a "namespace: vibewarden" line.
// The OTel adapter already names metrics with the vibewarden_ prefix, so adding
// namespace would produce double-prefixed names like vibewarden_vibewarden_*.
func TestOtelCollectorConfig_NoDoubleNamespace(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/otel-collector-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading otel-collector-config.yml.tmpl: %v", err)
	}
	content := string(data)

	if strings.Contains(content, "namespace: vibewarden") {
		t.Error("otel-collector-config.yml.tmpl must not contain 'namespace: vibewarden': " +
			"the OTel adapter already prefixes metric names with vibewarden_, adding the " +
			"Prometheus exporter namespace would produce double-prefixed names like " +
			"vibewarden_vibewarden_requests_total")
	}
}

// TestOtelCollectorConfig_PrometheusExporterPresent verifies that the Prometheus
// exporter stanza is still present in the OTel Collector config after removing
// the namespace field.
func TestOtelCollectorConfig_PrometheusExporterPresent(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/otel-collector-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading otel-collector-config.yml.tmpl: %v", err)
	}
	content := string(data)

	checks := []struct {
		name    string
		present string
	}{
		{"prometheus exporter section", "prometheus:"},
		{"prometheus endpoint", "endpoint: 0.0.0.0:8889"},
		{"const_labels", "const_labels:"},
		{"source label", "source: otel_collector"},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(content, tc.present) {
				t.Errorf("otel-collector-config.yml.tmpl must contain %q", tc.present)
			}
		})
	}
}

// TestOtelCollectorConfig_TracesPipelinePresent verifies that the OTel Collector
// config includes a traces pipeline that forwards to Jaeger.
func TestOtelCollectorConfig_TracesPipelinePresent(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/otel-collector-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading otel-collector-config.yml.tmpl: %v", err)
	}
	content := string(data)

	checks := []struct {
		name    string
		present string
	}{
		{"jaeger exporter section", "otlp_grpc/jaeger:"},
		{"jaeger endpoint", "jaeger:4317"},
		{"traces pipeline", "traces:"},
		{"traces exporters", "[otlp_grpc/jaeger]"},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(content, tc.present) {
				t.Errorf("otel-collector-config.yml.tmpl must contain %q", tc.present)
			}
		})
	}
}

// TestOtelCollectorConfig_NoRemovedOrDeprecatedComponents verifies that the OTel
// Collector config names no component type the pinned image has dropped,
// deprecated or renamed. All of these only surface when the container boots: a
// removed type makes the collector exit, a deprecated or aliased one logs a
// warning at startup, and the config sets telemetry log level `warn` so the
// warnings reach the container log on every boot.
func TestOtelCollectorConfig_NoRemovedOrDeprecatedComponents(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/otel-collector-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading otel-collector-config.yml.tmpl: %v", err)
	}
	content := string(data)

	checks := []struct {
		name   string
		absent string
		reason string
	}{
		{
			name:   "removed loki exporter",
			absent: "\n  loki:",
			reason: "the contrib `loki` exporter was removed in v0.131.0; push to Loki's OTLP endpoint with otlp_http instead",
		},
		{
			name:   "deprecated batch processor",
			absent: "\n  batch:",
			reason: "the `batch` processor was deprecated in collector v0.167.0; use `queue_batch` instead",
		},
		{
			name:   "deprecated batch processor in a pipeline",
			absent: "[batch]",
			reason: "the `batch` processor was deprecated in collector v0.167.0; use `queue_batch` instead",
		},
		{
			name:   "deprecated otlphttp exporter alias",
			absent: "otlphttp",
			reason: "the `otlphttp` exporter was renamed to `otlp_http` in collector v0.144.0; the alias still works but warns at startup",
		},
		{
			name:   "deprecated otlp exporter alias",
			absent: "otlp/",
			reason: "the `otlp` exporter was renamed to `otlp_grpc` in collector v0.144.0; the alias still works but warns at startup. " +
				"The `otlp` receiver keeps its name, so only exporter ids of the form `otlp/<name>` are rejected here",
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(content, tc.absent) {
				t.Errorf("otel-collector-config.yml.tmpl must not contain %q: %s", tc.absent, tc.reason)
			}
		})
	}
}

// TestOtelCollectorConfig_LogsPipelineUsesLokiOTLP verifies that the logs
// pipeline pushes to Loki's native OTLP endpoint. The otlp_http exporter
// appends /v1/logs to the configured endpoint, so the endpoint itself must stop
// at /otlp.
func TestOtelCollectorConfig_LogsPipelineUsesLokiOTLP(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/otel-collector-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading otel-collector-config.yml.tmpl: %v", err)
	}
	content := string(data)

	checks := []struct {
		name    string
		present string
	}{
		{"loki otlp_http exporter section", "otlp_http/loki:"},
		{"loki otlp endpoint", "endpoint: http://loki:3100/otlp"},
		{"logs exporters", "[otlp_http/loki]"},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(content, tc.present) {
				t.Errorf("otel-collector-config.yml.tmpl must contain %q", tc.present)
			}
		})
	}
}

// TestLokiConfig_AllowsStructuredMetadata verifies that Loki keeps structured
// metadata enabled. Loki rejects a push to its native OTLP endpoint — the one
// the collector's logs pipeline now uses — when the setting is off, so the
// generated stack must not rely on the upstream default staying true.
func TestLokiConfig_AllowsStructuredMetadata(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/loki-config.yml.tmpl")
	if err != nil {
		t.Fatalf("reading loki-config.yml.tmpl: %v", err)
	}

	if !strings.Contains(string(data), "allow_structured_metadata: true") {
		t.Error("loki-config.yml.tmpl must set allow_structured_metadata: true: " +
			"Loki rejects OTLP log pushes without it, which would silently empty the collector's logs pipeline")
	}
}

// TestDashboard_LokiQueriesUseServiceLabel verifies that all four Loki log panel
// queries in the Grafana dashboard use the {service="vibewarden"} label selector
// instead of the {container="vibewarden"} selector. Promtail sets `service` from
// the Compose service label and `container` from the container name; the two
// coincide for the sidecar today, but only `service` survives a container
// rename. The collector's own Loki stream is labelled `service_name` by Loki's
// OTLP ingestion and is not what these panels read.
func TestDashboard_LokiQueriesUseServiceLabel(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/vibewarden-dashboard.json")
	if err != nil {
		t.Fatalf("reading vibewarden-dashboard.json: %v", err)
	}
	content := string(data)

	if strings.Contains(content, `container=\"vibewarden\"`) || strings.Contains(content, `container="vibewarden"`) {
		t.Error(`vibewarden-dashboard.json must not contain container="vibewarden" in Loki queries: ` +
			`the panels select on the "service" label Promtail derives from the Compose service, ` +
			`not Docker's "container" label`)
	}
}

// TestDashboard_LokiPanelsCovered verifies that all four expected Loki log panels
// use the {service="vibewarden"} label selector.
func TestDashboard_LokiPanelsCovered(t *testing.T) {
	data, err := templates.FS.ReadFile("observability/vibewarden-dashboard.json")
	if err != nil {
		t.Fatalf("reading vibewarden-dashboard.json: %v", err)
	}
	content := string(data)

	// The dashboard has 4 Loki log panels (IDs 20, 21, 22, 23). Each should
	// reference the Promtail-set label. Count occurrences of the correct selector.
	const wantSelector = `service=\"vibewarden\"`
	count := strings.Count(content, wantSelector)
	const wantCount = 4
	if count != wantCount {
		t.Errorf("vibewarden-dashboard.json contains %d occurrence(s) of %q, want %d: "+
			"all 4 Loki log panels (Log Stream, Auth Events, Rate Limit Events, Security Events) "+
			"must use the service label", count, wantSelector, wantCount)
	}
}
