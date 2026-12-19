package fsprobe_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vibewarden/vibewarden/internal/adapters/fsprobe"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// skipIfRoot skips a permission-dependent case when the test process is uid 0,
// because root bypasses the mode bits the case relies on. CI and developer
// machines run as a normal user, so the case still has coverage where it counts.
func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root: permission bits are not enforced, nothing to assert")
	}
}

func TestProbe_ProbeWritableDir(t *testing.T) {
	probe := fsprobe.New()

	tests := []struct {
		name    string
		setup   func(t *testing.T) string
		wantErr error
	}{
		{
			name:  "writable directory",
			setup: func(t *testing.T) string { return t.TempDir() },
		},
		{
			name: "missing directory is created",
			setup: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "nested", "caddy")
			},
		},
		{
			name: "unwritable directory",
			setup: func(t *testing.T) string {
				skipIfRoot(t)
				dir := filepath.Join(t.TempDir(), "locked")
				if err := os.Mkdir(dir, 0o500); err != nil {
					t.Fatalf("creating locked dir: %v", err)
				}
				return dir
			},
			wantErr: ports.ErrProbeNotWritable,
		},
		{
			name: "path is a file, not a directory",
			setup: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "notadir")
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Fatalf("creating file: %v", err)
				}
				return path
			},
			wantErr: ports.ErrProbeNotWritable,
		},
		{
			name:    "empty path",
			setup:   func(*testing.T) string { return "" },
			wantErr: ports.ErrProbeDirMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tt.setup(t)

			err := probe.ProbeWritableDir(context.Background(), dir)

			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("ProbeWritableDir(%q) = %v, want nil", dir, err)
				}
				// A successful probe must leave nothing behind.
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					t.Fatalf("reading %q: %v", dir, readErr)
				}
				if len(entries) != 0 {
					t.Errorf("ProbeWritableDir(%q) left %d entries behind, want 0", dir, len(entries))
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ProbeWritableDir(%q) = %v, want %v", dir, err, tt.wantErr)
			}
		})
	}
}

func TestProbe_ProbeReadableFile(t *testing.T) {
	probe := fsprobe.New()

	tests := []struct {
		name    string
		setup   func(t *testing.T) string
		wantErr error
	}{
		{
			name: "readable file",
			setup: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "cert.pem")
				if err := os.WriteFile(path, []byte("cert"), 0o600); err != nil {
					t.Fatalf("writing cert: %v", err)
				}
				return path
			},
		},
		{
			name: "missing file",
			setup: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "absent.pem")
			},
			wantErr: ports.ErrProbeFileMissing,
		},
		{
			name: "unreadable file",
			setup: func(t *testing.T) string {
				skipIfRoot(t)
				path := filepath.Join(t.TempDir(), "key.pem")
				if err := os.WriteFile(path, []byte("key"), 0o000); err != nil {
					t.Fatalf("writing key: %v", err)
				}
				return path
			},
			wantErr: ports.ErrProbeNotReadable,
		},
		{
			name:    "empty path",
			setup:   func(*testing.T) string { return "" },
			wantErr: ports.ErrProbeFileMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := tt.setup(t)

			err := probe.ProbeReadableFile(context.Background(), path)

			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("ProbeReadableFile(%q) = %v, want nil", path, err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ProbeReadableFile(%q) = %v, want %v", path, err, tt.wantErr)
			}
		})
	}
}

// TestProbe_RespectsCancelledContext confirms both probes bail out on a
// cancelled context instead of touching the filesystem.
func TestProbe_RespectsCancelledContext(t *testing.T) {
	probe := fsprobe.New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := probe.ProbeWritableDir(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Errorf("ProbeWritableDir with cancelled ctx = %v, want context.Canceled", err)
	}
	if err := probe.ProbeReadableFile(ctx, filepath.Join(t.TempDir(), "x")); !errors.Is(err, context.Canceled) {
		t.Errorf("ProbeReadableFile with cancelled ctx = %v, want context.Canceled", err)
	}
}
