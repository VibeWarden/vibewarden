package proxycfg_test

import (
	"testing"
	"time"

	"github.com/vibewarden/vibewarden/internal/app/proxycfg"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

func TestServerTimeouts(t *testing.T) {
	const off = ports.TimeoutDisabled

	tests := []struct {
		name           string
		serverCfg      config.ServerConfig
		wantRead       time.Duration
		wantWrite      time.Duration
		wantIdle       time.Duration
		wantReadHeader time.Duration
		wantReadIdle   time.Duration
		wantWriteIdle  time.Duration
	}{
		{
			name:           "empty strings use defaults",
			serverCfg:      config.ServerConfig{},
			wantRead:       30 * time.Second,
			wantWrite:      60 * time.Second,
			wantIdle:       120 * time.Second,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
		{
			name: "explicit zero disables every timeout",
			serverCfg: config.ServerConfig{
				ReadTimeout:       "0",
				WriteTimeout:      "0",
				IdleTimeout:       "0",
				ReadHeaderTimeout: "0",
				ReadIdleTimeout:   "0",
				WriteIdleTimeout:  "0",
			},
			wantRead:       off,
			wantWrite:      off,
			wantIdle:       off,
			wantReadHeader: off,
			wantReadIdle:   off,
			wantWriteIdle:  off,
		},
		{
			name: "zero durations with a unit disable too",
			serverCfg: config.ServerConfig{
				ReadTimeout:       "0s",
				WriteTimeout:      "0ms",
				IdleTimeout:       "0m",
				ReadHeaderTimeout: "0s",
				ReadIdleTimeout:   "0h",
				WriteIdleTimeout:  "0s",
			},
			wantRead:       off,
			wantWrite:      off,
			wantIdle:       off,
			wantReadHeader: off,
			wantReadIdle:   off,
			wantWriteIdle:  off,
		},
		{
			name: "custom valid durations are parsed",
			serverCfg: config.ServerConfig{
				ReadTimeout:       "10s",
				WriteTimeout:      "20s",
				IdleTimeout:       "90s",
				ReadHeaderTimeout: "15s",
				ReadIdleTimeout:   "5m",
				WriteIdleTimeout:  "45s",
			},
			wantRead:       10 * time.Second,
			wantWrite:      20 * time.Second,
			wantIdle:       90 * time.Second,
			wantReadHeader: 15 * time.Second,
			wantReadIdle:   5 * time.Minute,
			wantWriteIdle:  45 * time.Second,
		},
		{
			name: "invalid read timeout falls back to default",
			serverCfg: config.ServerConfig{
				ReadTimeout:  "notaduration",
				WriteTimeout: "60s",
				IdleTimeout:  "120s",
			},
			wantRead:       30 * time.Second,
			wantWrite:      60 * time.Second,
			wantIdle:       120 * time.Second,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
		{
			name: "invalid write timeout falls back to default",
			serverCfg: config.ServerConfig{
				ReadTimeout:  "30s",
				WriteTimeout: "bad",
				IdleTimeout:  "120s",
			},
			wantRead:       30 * time.Second,
			wantWrite:      60 * time.Second,
			wantIdle:       120 * time.Second,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
		{
			name: "invalid idle timeout falls back to default",
			serverCfg: config.ServerConfig{
				ReadTimeout:  "30s",
				WriteTimeout: "60s",
				IdleTimeout:  "bad",
			},
			wantRead:       30 * time.Second,
			wantWrite:      60 * time.Second,
			wantIdle:       120 * time.Second,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
		{
			name: "invalid idle limits fall back to one minute",
			serverCfg: config.ServerConfig{
				ReadHeaderTimeout: "soon",
				ReadIdleTimeout:   "later",
				WriteIdleTimeout:  "never",
			},
			wantRead:       30 * time.Second,
			wantWrite:      60 * time.Second,
			wantIdle:       120 * time.Second,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
		{
			name: "minute durations are accepted",
			serverCfg: config.ServerConfig{
				ReadTimeout:  "1m",
				WriteTimeout: "2m",
				IdleTimeout:  "5m",
			},
			wantRead:       time.Minute,
			wantWrite:      2 * time.Minute,
			wantIdle:       5 * time.Minute,
			wantReadHeader: time.Minute,
			wantReadIdle:   time.Minute,
			wantWriteIdle:  time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Server: tt.serverCfg}
			got := proxycfg.ServerTimeouts(cfg)
			want := ports.ServerTimeoutsConfig{
				ReadTimeout:       tt.wantRead,
				WriteTimeout:      tt.wantWrite,
				IdleTimeout:       tt.wantIdle,
				ReadHeaderTimeout: tt.wantReadHeader,
				ReadIdleTimeout:   tt.wantReadIdle,
				WriteIdleTimeout:  tt.wantWriteIdle,
			}
			if got != want {
				t.Errorf("ServerTimeouts() = %+v, want %+v", got, want)
			}
		})
	}
}
