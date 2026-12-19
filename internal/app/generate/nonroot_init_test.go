package generate_test

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/vibewarden/vibewarden/internal/config"
)

// TestGenerate_VibewardenInitService covers the one-shot container that aligns
// the cert volume's ownership with the sidecar's uid (ADR-117 §5).
//
// These are artifact assertions on the rendered compose file rather than on the
// template source, because the gates that decide whether the service appears at
// all live in the template's conditionals, not in Go.
func TestGenerate_VibewardenInitService(t *testing.T) {
	tests := []struct {
		name     string
		tls      config.TLSConfig
		wantInit bool
	}{
		{
			name:     "letsencrypt stack gets the init service",
			tls:      config.TLSConfig{Enabled: true, Provider: "letsencrypt", Domain: "example.com"},
			wantInit: true,
		},
		{
			name:     "self-signed stack gets the init service",
			tls:      config.TLSConfig{Enabled: true, Provider: "self-signed"},
			wantInit: true,
		},
		{
			name:     "TLS disabled has no cert volume, so no init service",
			tls:      config.TLSConfig{Enabled: false},
			wantInit: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8443},
				Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
				TLS:      tt.tls,
			}
			compose := string(renderCompose(t, cfg))

			// Services are decoded lazily: other services in the stack carry a
			// scalar `command:`, so only the init service is decoded into the
			// typed shape below.
			var doc struct {
				Services map[string]yaml.Node `yaml:"services"`
			}
			if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
				t.Fatalf("rendered compose is not valid YAML: %v\n%s", err, compose)
			}

			var init struct {
				User       string   `yaml:"user"`
				Entrypoint []string `yaml:"entrypoint"`
				Command    []string `yaml:"command"`
				Volumes    []string `yaml:"volumes"`
				Restart    string   `yaml:"restart"`
			}
			node, ok := doc.Services["vibewarden-init"]
			if ok {
				if err := node.Decode(&init); err != nil {
					t.Fatalf("decoding vibewarden-init service: %v\n%s", err, compose)
				}
			}
			if !tt.wantInit {
				if ok {
					t.Errorf("vibewarden-init must not be rendered when there is no cert volume:\n%s", compose)
				}
				if strings.Contains(compose, "service_completed_successfully") {
					t.Errorf("sidecar must not wait on a service that is not rendered:\n%s", compose)
				}
				return
			}
			if !ok {
				t.Fatalf("rendered compose has no vibewarden-init service:\n%s", compose)
			}

			// Root, because the volume it has to chown is root-owned.
			if init.User != "0:0" {
				t.Errorf("vibewarden-init user = %q, want \"0:0\"", init.User)
			}
			if got, want := strings.Join(init.Entrypoint, " "), "/bin/chown -R 10001:10001 /data"; got != want {
				t.Errorf("vibewarden-init entrypoint = %q, want %q", got, want)
			}
			// An explicit empty command: without it the image's CMD ["serve"]
			// is appended to the chown argv and the container exits non-zero.
			if init.Command == nil || len(init.Command) != 0 {
				t.Errorf("vibewarden-init command = %v, want an explicit empty list", init.Command)
			}
			if got, want := strings.Join(init.Volumes, " "), "vibewarden-data:/data"; got != want {
				t.Errorf("vibewarden-init volumes = %q, want %q", got, want)
			}
			if init.Restart != "no" {
				t.Errorf("vibewarden-init restart = %q, want \"no\"", init.Restart)
			}

			if !strings.Contains(compose, "vibewarden-init:\n        condition: service_completed_successfully") {
				t.Errorf("sidecar does not depend on vibewarden-init completing successfully:\n%s", compose)
			}
		})
	}
}
