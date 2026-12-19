package preflight_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/app/preflight"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// fakeProbe is a ports.FSProbe that fails for the paths listed in its maps and
// records every path it was asked about, so a test can assert both the verdict
// and that the right path was probed.
type fakeProbe struct {
	dirErrs    map[string]error
	fileErrs   map[string]error
	dirsSeen   []string
	filesSeen  []string
	ctxCapture context.Context //nolint:containedctx // recorded only to assert propagation
}

func (f *fakeProbe) ProbeWritableDir(ctx context.Context, dir string) error {
	f.ctxCapture = ctx
	f.dirsSeen = append(f.dirsSeen, dir)
	return f.dirErrs[dir]
}

func (f *fakeProbe) ProbeReadableFile(ctx context.Context, path string) error {
	f.ctxCapture = ctx
	f.filesSeen = append(f.filesSeen, path)
	return f.fileErrs[path]
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

const defaultStorageDir = "/root/.local/share/caddy"

func TestService_CheckTLSPaths(t *testing.T) {
	tests := []struct {
		name      string
		cfg       *config.Config
		probe     *fakeProbe
		wantErr   error
		wantInMsg []string
		wantDirs  []string
		wantFiles []string
	}{
		{
			name:     "tls disabled skips every probe",
			cfg:      &config.Config{TLS: config.TLSConfig{Enabled: false, StoragePath: "/nope"}},
			probe:    &fakeProbe{dirErrs: map[string]error{"/nope": ports.ErrProbeNotWritable}},
			wantDirs: nil,
		},
		{
			name:     "nil config is a no-op",
			cfg:      nil,
			probe:    &fakeProbe{},
			wantDirs: nil,
		},
		{
			name:     "writable storage directory passes",
			cfg:      &config.Config{TLS: config.TLSConfig{Enabled: true, Provider: "letsencrypt", StoragePath: defaultStorageDir}},
			probe:    &fakeProbe{},
			wantDirs: []string{defaultStorageDir},
		},
		{
			name: "unwritable storage directory fails with the chown remediation",
			cfg:  &config.Config{TLS: config.TLSConfig{Enabled: true, Provider: "letsencrypt", StoragePath: defaultStorageDir}},
			probe: &fakeProbe{dirErrs: map[string]error{
				defaultStorageDir: ports.ErrProbeNotWritable,
			}},
			wantErr: preflight.ErrPathUnusable,
			wantInMsg: []string{
				defaultStorageDir,
				"uid 10001",
				"chown -R 10001:10001 /data",
				"vibewarden-init",
			},
			wantDirs: []string{defaultStorageDir},
		},
		{
			name:     "empty storage path falls back to the Caddy default directory",
			cfg:      &config.Config{TLS: config.TLSConfig{Enabled: true, Provider: "self-signed"}},
			probe:    &fakeProbe{},
			wantDirs: []string{defaultStorageDir},
		},
		{
			name: "external provider probes cert and key, not the storage directory",
			cfg: &config.Config{TLS: config.TLSConfig{
				Enabled:  true,
				Provider: "external",
				CertPath: "/etc/tls/cert.pem",
				KeyPath:  "/etc/tls/key.pem",
			}},
			probe:     &fakeProbe{},
			wantDirs:  nil,
			wantFiles: []string{"/etc/tls/cert.pem", "/etc/tls/key.pem"},
		},
		{
			name: "missing cert file fails",
			cfg: &config.Config{TLS: config.TLSConfig{
				Enabled:  true,
				Provider: "external",
				CertPath: "/etc/tls/cert.pem",
				KeyPath:  "/etc/tls/key.pem",
			}},
			probe: &fakeProbe{fileErrs: map[string]error{
				"/etc/tls/cert.pem": ports.ErrProbeFileMissing,
			}},
			wantErr:   preflight.ErrPathUnusable,
			wantInMsg: []string{"/etc/tls/cert.pem", "tls.cert_path", "uid 10001"},
			wantFiles: []string{"/etc/tls/cert.pem"},
		},
		{
			name: "unreadable key file fails with a chown remediation naming the file",
			cfg: &config.Config{TLS: config.TLSConfig{
				Enabled:  true,
				Provider: "external",
				CertPath: "/etc/tls/cert.pem",
				KeyPath:  "/etc/tls/key.pem",
			}},
			probe: &fakeProbe{fileErrs: map[string]error{
				"/etc/tls/key.pem": ports.ErrProbeNotReadable,
			}},
			wantErr:   preflight.ErrPathUnusable,
			wantInMsg: []string{"tls.key_path", "chown 10001 /etc/tls/key.pem"},
			wantFiles: []string{"/etc/tls/cert.pem", "/etc/tls/key.pem"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := preflight.NewService(tt.probe, defaultStorageDir, testLogger()).
				WithEUID(func() int { return 10001 })

			err := svc.CheckTLSPaths(context.Background(), tt.cfg)

			if tt.wantErr == nil && err != nil {
				t.Fatalf("CheckTLSPaths() = %v, want nil", err)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("CheckTLSPaths() = %v, want error wrapping %v", err, tt.wantErr)
				}
				for _, want := range tt.wantInMsg {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error message %q does not contain %q", err.Error(), want)
					}
				}
			}

			if got := strings.Join(tt.probe.dirsSeen, ","); got != strings.Join(tt.wantDirs, ",") {
				t.Errorf("probed dirs = %v, want %v", tt.probe.dirsSeen, tt.wantDirs)
			}
			if got := strings.Join(tt.probe.filesSeen, ","); got != strings.Join(tt.wantFiles, ",") {
				t.Errorf("probed files = %v, want %v", tt.probe.filesSeen, tt.wantFiles)
			}
		})
	}
}

// TestService_CheckTLSPaths_PreservesProbeCause confirms the specific
// ports.ErrProbe* cause survives wrapping, so callers can tell "the volume is
// root-owned" from "the path is not there at all".
func TestService_CheckTLSPaths_PreservesProbeCause(t *testing.T) {
	probe := &fakeProbe{dirErrs: map[string]error{defaultStorageDir: ports.ErrProbeNotWritable}}
	svc := preflight.NewService(probe, defaultStorageDir, testLogger())

	err := svc.CheckTLSPaths(context.Background(), &config.Config{
		TLS: config.TLSConfig{Enabled: true, Provider: "letsencrypt", StoragePath: defaultStorageDir},
	})

	if !errors.Is(err, ports.ErrProbeNotWritable) {
		t.Errorf("CheckTLSPaths() = %v, want error wrapping ports.ErrProbeNotWritable", err)
	}

	var pathErr *preflight.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("CheckTLSPaths() = %v, want a *preflight.PathError", err)
	}
	if pathErr.Path != defaultStorageDir {
		t.Errorf("PathError.Path = %q, want %q", pathErr.Path, defaultStorageDir)
	}
}

// TestService_CheckTLSPaths_PropagatesContext guards against a future
// refactor passing context.Background() to the probe, which would make the
// check unstoppable during a slow startup.
func TestService_CheckTLSPaths_PropagatesContext(t *testing.T) {
	type ctxKey struct{}
	probe := &fakeProbe{}
	svc := preflight.NewService(probe, defaultStorageDir, testLogger())
	ctx := context.WithValue(context.Background(), ctxKey{}, "sentinel")

	if err := svc.CheckTLSPaths(ctx, &config.Config{
		TLS: config.TLSConfig{Enabled: true, Provider: "letsencrypt", StoragePath: defaultStorageDir},
	}); err != nil {
		t.Fatalf("CheckTLSPaths() = %v, want nil", err)
	}

	if got := probe.ctxCapture.Value(ctxKey{}); got != "sentinel" {
		t.Errorf("probe received ctx value %v, want %q", got, "sentinel")
	}
}
