package bundle_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	bundleapp "github.com/vibewarden/vibewarden/internal/app/bundle"
	"github.com/vibewarden/vibewarden/internal/config"
)

// The bundle paths that the sidecar container reads must stay readable by uid
// 10001 (ADR-117). The sidecar does not own them — the host user who ran
// `vibew bundle` does — so only the world bits apply inside the container: a
// 0600 config is unreadable and a 0700 sites/ directory is not traversable.
// Neither failure reproduces on macOS, where Docker Desktop's VirtioFS remaps
// bind-mount ownership, so a mode assertion is the only thing that catches it.
//
// These tests also cover the repair direction: an earlier vibew wrote these
// paths owner-only, and re-running `vibew bundle` has to fix the mode rather
// than leave it (os.WriteFile does not touch the mode of an existing file and
// os.MkdirAll is a no-op on an existing directory).

// assertMode fails the test unless path has exactly the given permission bits.
func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %04o, want %04o", path, got, want)
	}
}

func TestBundle_SingleSite_MountedConfigReadableBySidecar(t *testing.T) {
	tests := []struct {
		name string
		// seedMode, when non-zero, pre-creates vibewarden.yaml with that mode
		// to emulate a bundle produced by an earlier vibew.
		seedMode fs.FileMode
	}{
		{name: "fresh bundle"},
		{name: "re-bundle over an owner-only config", seedMode: 0o600},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skipOnWindows(t)

			outputDir := t.TempDir()
			configPath := filepath.Join(outputDir, "vibewarden.yaml")

			if tt.seedMode != 0 {
				if err := os.WriteFile(configPath, []byte("server:\n  port: 8443\n"), tt.seedMode); err != nil {
					t.Fatalf("seeding config: %v", err)
				}
				if err := os.Chmod(configPath, tt.seedMode); err != nil {
					t.Fatalf("chmod seed: %v", err)
				}
			}

			svc := bundleapp.NewService(&fakeExecutor{}, &fakeGenerator{})
			err := svc.Bundle(context.Background(), bundleapp.BundleOptions{
				Config: &config.Config{
					Server:   config.ServerConfig{Port: 8443},
					Upstream: config.UpstreamConfig{Host: "localhost", Port: 3000},
					App:      config.AppConfig{Image: "myapp:latest"},
				},
				ConfigPath:  filepath.Join(t.TempDir(), "vibewarden.yaml"),
				ProjectName: "myproject",
				OutputDir:   outputDir,
			})
			if err != nil {
				t.Fatalf("Bundle() error = %v", err)
			}

			// Mounted as /etc/vibewarden/vibewarden.yaml:ro.
			assertMode(t, configPath, bundleapp.MountedFilePerm)
		})
	}
}

func TestBundle_MultiSite_MountedSitesTreeTraversableBySidecar(t *testing.T) {
	tests := []struct {
		name string
		// seedDirMode, when non-zero, pre-creates sites/<project>/ with that
		// mode to emulate a bundle produced by an earlier vibew.
		seedDirMode fs.FileMode
	}{
		{name: "fresh bundle"},
		{name: "re-bundle over an owner-only sites tree", seedDirMode: 0o700},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skipOnWindows(t)

			outputDir := t.TempDir()
			sitesDir := filepath.Join(outputDir, "sites")
			siteDir := filepath.Join(sitesDir, "blog")

			if tt.seedDirMode != 0 {
				if err := os.MkdirAll(siteDir, tt.seedDirMode); err != nil {
					t.Fatalf("seeding sites tree: %v", err)
				}
				for _, dir := range []string{sitesDir, siteDir} {
					if err := os.Chmod(dir, tt.seedDirMode); err != nil {
						t.Fatalf("chmod seed %s: %v", dir, err)
					}
				}
			}

			svc := bundleapp.NewService(&fakeExecutor{}, &fakeGenerator{})
			err := svc.Bundle(context.Background(), bundleapp.BundleOptions{
				Config: &config.Config{
					Server:   config.ServerConfig{Port: 443},
					Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
					App:      config.AppConfig{Image: "myapp:latest"},
				},
				ConfigPath:  filepath.Join(t.TempDir(), "vibewarden.yaml"),
				ProjectName: "blog",
				MultiSite:   true,
				OutputDir:   outputDir,
			})
			if err != nil {
				t.Fatalf("Bundle() error = %v", err)
			}

			// The sidecar mounts ../sites read-only, then ReadDirs sites/ and
			// opens sites/<project>/vibewarden.yaml (config/sites.LoadSites).
			assertMode(t, sitesDir, bundleapp.MountedDirPerm)
			assertMode(t, siteDir, bundleapp.MountedDirPerm)
			assertMode(t, filepath.Join(siteDir, "vibewarden.yaml"), bundleapp.MountedFilePerm)

			// The per-app compose file is read by Docker on the host, never by
			// the sidecar, so it stays owner-only.
			assertMode(t, filepath.Join(siteDir, "docker-compose.yml"), 0o600)
		})
	}
}

func TestBundleSidecar_GlobalYAMLReadableBySidecar(t *testing.T) {
	skipOnWindows(t)

	outputDir := t.TempDir()
	svc := bundleapp.NewService(&fakeExecutor{}, &fakeGenerator{})

	if err := svc.BundleSidecar(context.Background(), &config.Config{
		Server: config.ServerConfig{Port: 443},
	}, outputDir); err != nil {
		t.Fatalf("BundleSidecar() error = %v", err)
	}

	sidecarDir := filepath.Join(outputDir, ".sidecar")

	// Mounted as /etc/vibewarden/global.yaml:ro and read by uid 10001.
	assertMode(t, filepath.Join(sidecarDir, "global.yaml"), bundleapp.MountedFilePerm)

	// The compose file is host-side only, and the directory around it must NOT
	// be widened: a file bind mount is resolved by dockerd as root, so the
	// container never traverses it, and sibling bundle directories hold .env
	// and .credentials.
	assertMode(t, filepath.Join(sidecarDir, "docker-compose.yml"), 0o600)
	assertMode(t, sidecarDir, bundleapp.DirPerm)
}
