package config

import (
	"log/slog"

	"github.com/vibewarden/vibewarden/internal/domain/latency"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// BuildSlowRequestPortsConfig translates telemetry.slow_request into its
// ports-level form, parsing the Go duration strings and splitting the single
// YAML overrides list into the typed path and route slices.
//
// The mapper lives in internal/config (not internal/ports) so that
// internal/ports continues to depend only on stdlib and internal/domain/*.
//
// Config.Validate has already rejected unparsable, zero and negative durations
// by the time this runs, so a parse error here means the config reached the
// wiring path unvalidated. The defensive fallback is a disabled config —
// detection off rather than detection wrong — mirroring
// buildBodySizePortsConfig. Pass a nil logger to use slog.Default().
//
// Detection is also reported disabled when telemetry itself is switched off:
// telemetry.enabled: false silences the counter and the event along with every
// other metric.
func BuildSlowRequestPortsConfig(cfg *Config, logger *slog.Logger) ports.SlowRequestConfig {
	if logger == nil {
		logger = slog.Default()
	}

	sr := cfg.Telemetry.SlowRequest
	if !cfg.Telemetry.Enabled || !sr.Enabled {
		return ports.SlowRequestConfig{}
	}

	threshold, err := parsePositiveDuration(sr.Threshold)
	if err != nil {
		logger.Warn("telemetry.slow_request.threshold is invalid — slow-request detection disabled",
			slog.String("error", err.Error()),
			slog.String("value", sr.Threshold),
		)
		return ports.SlowRequestConfig{}
	}

	out := ports.SlowRequestConfig{
		Enabled:   true,
		Threshold: threshold,
	}

	for _, ov := range sr.Overrides {
		d, ovErr := parsePositiveDuration(ov.Threshold)
		if ovErr != nil {
			logger.Warn("telemetry.slow_request override threshold is invalid — override skipped",
				slog.String("error", ovErr.Error()),
				slog.String("path", ov.Path),
				slog.String("route", ov.Route),
			)
			continue
		}

		switch {
		case ov.Path != "" && ov.Route == "":
			out.PathOverrides = append(out.PathOverrides, ports.SlowRequestPathOverride{
				Path:      ov.Path,
				Threshold: d,
			})
		case ov.Route != "" && ov.Path == "":
			out.RouteOverrides = append(out.RouteOverrides, ports.SlowRequestRouteOverride{
				Route:     ov.Route,
				Threshold: d,
			})
		default:
			logger.Warn("telemetry.slow_request override must set exactly one of path, route — override skipped",
				slog.String("path", ov.Path),
				slog.String("route", ov.Route),
			)
		}
	}

	return out
}

// BuildSlowRequestThresholds builds the domain value object the egress proxy
// evaluates each outbound call against. The returned zero value never reports a
// call as slow, which is what a disabled block degrades to.
func BuildSlowRequestThresholds(cfg *Config, logger *slog.Logger) latency.Thresholds {
	return SlowRequestThresholdsFromPorts(BuildSlowRequestPortsConfig(cfg, logger))
}

// SlowRequestThresholdsFromPorts converts an already-parsed
// ports.SlowRequestConfig into the domain value object. A disabled config
// yields the zero value.
func SlowRequestThresholdsFromPorts(cfg ports.SlowRequestConfig) latency.Thresholds {
	if !cfg.Enabled {
		return latency.Thresholds{}
	}

	paths := make([]latency.PathThreshold, 0, len(cfg.PathOverrides))
	for _, ov := range cfg.PathOverrides {
		paths = append(paths, latency.PathThreshold{Prefix: ov.Path, Threshold: ov.Threshold})
	}

	routes := make([]latency.RouteThreshold, 0, len(cfg.RouteOverrides))
	for _, ov := range cfg.RouteOverrides {
		routes = append(routes, latency.RouteThreshold{Route: ov.Route, Threshold: ov.Threshold})
	}

	return latency.NewThresholds(cfg.Threshold, paths, routes)
}
