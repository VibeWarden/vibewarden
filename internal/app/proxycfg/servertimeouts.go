// Package proxycfg holds the config.Config → ports.ProxyConfig mappings that
// are shared by more than one caller. The serve wiring and the eject use case
// must translate the same vibewarden.yaml into the same proxy configuration;
// keeping the mapping here stops the two from drifting apart.
package proxycfg

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// ServerTimeouts parses the server-level timeout duration strings and returns a
// ports.ServerTimeoutsConfig. An empty field takes its documented default
// (read: 30s, write: 60s, idle: 120s, read_header, read_idle and write_idle:
// 1m); unparseable values fall back to the same default with a warning. An
// explicit "0" yields ports.TimeoutDisabled, which the Caddy adapter emits as a
// negative duration so the proxy applies no default of its own.
func ServerTimeouts(cfg *config.Config) ports.ServerTimeoutsConfig {
	parseTimeout := func(raw, name, defaultVal string) time.Duration {
		if raw == "" {
			raw = defaultVal
		}
		if raw == "0" {
			// Caller explicitly disabled the timeout.
			return ports.TimeoutDisabled
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			slog.Default().Warn(fmt.Sprintf("server.%s parse error — using default %s", name, defaultVal),
				slog.String("error", err.Error()),
				slog.String("value", raw),
			)
			d, _ = time.ParseDuration(defaultVal)
		}
		if d == 0 {
			// "0s", "0ms" and friends mean the same as "0": a zero duration would
			// drop the key from the Caddy JSON and let Caddy restore its own default.
			return ports.TimeoutDisabled
		}
		return d
	}

	return ports.ServerTimeoutsConfig{
		ReadTimeout:       parseTimeout(cfg.Server.ReadTimeout, "read_timeout", "30s"),
		WriteTimeout:      parseTimeout(cfg.Server.WriteTimeout, "write_timeout", "60s"),
		IdleTimeout:       parseTimeout(cfg.Server.IdleTimeout, "idle_timeout", "120s"),
		ReadHeaderTimeout: parseTimeout(cfg.Server.ReadHeaderTimeout, "read_header_timeout", "1m"),
		ReadIdleTimeout:   parseTimeout(cfg.Server.ReadIdleTimeout, "read_idle_timeout", "1m"),
		WriteIdleTimeout:  parseTimeout(cfg.Server.WriteIdleTimeout, "write_idle_timeout", "1m"),
	}
}
