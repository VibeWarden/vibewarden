package config_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/config"
)

// TestUnknownKeys covers the non-fatal scan used by `vibewarden serve` (#1515).
// Unlike LoadStrict it never returns *UnknownKeyError — the offending keys are
// returned to the caller, which decides what to do with them.
func TestUnknownKeys(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		wantKeys []string
	}{
		{
			name:     "clean config",
			yaml:     "server:\n  port: 8443\nbody_size:\n  max: 10MB\n",
			wantKeys: nil,
		},
		{
			name:     "nested typo from the issue",
			yaml:     "body_size:\n  max_bytes: 1048576\n",
			wantKeys: []string{"body_size.max_bytes"},
		},
		{
			name:     "unknown top-level key",
			yaml:     "bogus_plugin:\n  enabled: true\n",
			wantKeys: []string{"bogus_plugin"},
		},
		{
			name:     "multiple keys sorted",
			yaml:     "tls:\n  dmain: example.com\nzzz_last: 1\naaa_first: 2\n",
			wantKeys: []string{"aaa_first", "tls.dmain", "zzz_last"},
		},
		{
			name:     "empty file",
			yaml:     "",
			wantKeys: nil,
		},
		{
			name:     "comments only",
			yaml:     "# nothing to see here\n",
			wantKeys: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vibewarden.yaml")
			if err := os.WriteFile(path, []byte(tt.yaml), 0o600); err != nil {
				t.Fatalf("writing config: %v", err)
			}

			got, err := config.UnknownKeys(path)
			if err != nil {
				t.Fatalf("UnknownKeys() error = %v, want nil", err)
			}
			if strings.Join(got, ",") != strings.Join(tt.wantKeys, ",") {
				t.Errorf("UnknownKeys() = %v, want %v", got, tt.wantKeys)
			}
		})
	}
}

// TestUnknownKeys_MissingFileAndEmptyPath verifies the scan is non-fatal for
// inputs the runtime loader also tolerates: no config file at all, or a config
// assembled purely from defaults and environment variables.
func TestUnknownKeys_MissingFileAndEmptyPath(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"empty path", ""},
		{"missing file", filepath.Join(t.TempDir(), "absent.yaml")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := config.UnknownKeys(tt.path)
			if err != nil {
				t.Fatalf("UnknownKeys(%q) error = %v, want nil", tt.path, err)
			}
			if len(got) != 0 {
				t.Errorf("UnknownKeys(%q) = %v, want no keys", tt.path, got)
			}
		})
	}
}

// TestUnknownKeys_InvalidYAML surfaces a parse failure to the caller instead of
// pretending the file is clean.
func TestUnknownKeys_InvalidYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vibewarden.yaml")
	if err := os.WriteFile(path, []byte("server:\n\tport: 8443\n"), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	if _, err := config.UnknownKeys(path); err == nil {
		t.Fatal("UnknownKeys() error = nil, want a parse error")
	}
}

// TestWarnUnknownKeys asserts the boot-time warning behaviour: a warning that
// names the file and every offending key, and silence otherwise.
func TestWarnUnknownKeys(t *testing.T) {
	writeConfig := func(t *testing.T, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "vibewarden.yaml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("writing config: %v", err)
		}
		return path
	}

	tests := []struct {
		name        string
		cfg         func(t *testing.T) *config.Config
		wantWarn    bool
		wantStrings []string
	}{
		{
			name: "unknown keys are warned about",
			cfg: func(t *testing.T) *config.Config {
				return &config.Config{SourceFile: writeConfig(t, "body_size:\n  max_bytes: 1048576\n")}
			},
			wantWarn:    true,
			wantStrings: []string{"body_size.max_bytes", "unknown config key(s)"},
		},
		{
			name: "clean config stays silent",
			cfg: func(t *testing.T) *config.Config {
				return &config.Config{SourceFile: writeConfig(t, "body_size:\n  max: 10MB\n")}
			},
			wantWarn: false,
		},
		{
			name: "unparseable config warns about the scan failure",
			cfg: func(t *testing.T) *config.Config {
				return &config.Config{SourceFile: writeConfig(t, "server:\n\tport: 8443\n")}
			},
			wantWarn:    true,
			wantStrings: []string{"could not scan config for unknown keys"},
		},
		{
			name: "no source file stays silent",
			cfg: func(*testing.T) *config.Config {
				return &config.Config{}
			},
			wantWarn: false,
		},
		{
			name:     "nil config stays silent",
			cfg:      func(*testing.T) *config.Config { return nil },
			wantWarn: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := captureLogger(&logBuf)

			config.WarnUnknownKeys(tt.cfg(t), logger)

			out := logBuf.String()
			if gotWarn := strings.Contains(out, "level=WARN"); gotWarn != tt.wantWarn {
				t.Fatalf("WarnUnknownKeys() warned = %v, want %v (log: %q)", gotWarn, tt.wantWarn, out)
			}
			for _, want := range tt.wantStrings {
				if !strings.Contains(out, want) {
					t.Errorf("WarnUnknownKeys() log = %q, want it to contain %q", out, want)
				}
			}
		})
	}
}

// TestWarnUnknownKeys_JSONShape pins the warning as it appears under the
// default log.format: json, which is the form documented in
// docs/troubleshooting.md. A rename of the msg or of the file/keys attributes
// makes the documented example wrong, so it is asserted field by field.
func TestWarnUnknownKeys_JSONShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vibewarden.yaml")
	if err := os.WriteFile(path, []byte("body_size:\n  max_bytes: 1048576\n"), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	config.WarnUnknownKeys(&config.Config{SourceFile: path}, logger)

	var got struct {
		Level string   `json:"level"`
		Msg   string   `json:"msg"`
		File  string   `json:"file"`
		Keys  []string `json:"keys"`
	}
	if err := json.Unmarshal(logBuf.Bytes(), &got); err != nil {
		t.Fatalf("unmarshalling log line %q: %v", logBuf.String(), err)
	}

	if got.Level != "WARN" {
		t.Errorf("level = %q, want %q", got.Level, "WARN")
	}
	wantMsg := "unknown config key(s) ignored — check for typos, these settings have no effect"
	if got.Msg != wantMsg {
		t.Errorf("msg = %q, want %q", got.Msg, wantMsg)
	}
	if got.File != path {
		t.Errorf("file = %q, want %q", got.File, path)
	}
	if len(got.Keys) != 1 || got.Keys[0] != "body_size.max_bytes" {
		t.Errorf("keys = %v, want %v", got.Keys, []string{"body_size.max_bytes"})
	}
}

// TestLoad_SetsSourceFile guards the field WarnUnknownKeys depends on: the
// runtime loader must record the absolute path of the file it actually read.
func TestLoad_SetsSourceFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vibewarden.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8443\n"), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	wantAbs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("Abs() error = %v", err)
	}
	if cfg.SourceFile != wantAbs {
		t.Errorf("cfg.SourceFile = %q, want %q", cfg.SourceFile, wantAbs)
	}
}
