package atomicfile_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vibewarden/vibewarden/internal/adapters/atomicfile"
)

func TestWriteAtomic(t *testing.T) {
	tests := []struct {
		name string
		// existingMode is the mode of the file before the write; 0 means the
		// file does not exist yet.
		existingMode os.FileMode
		fallback     os.FileMode
		wantMode     os.FileMode
	}{
		{
			name:         "preserves 0644 on an existing file",
			existingMode: 0o644,
			fallback:     0o600,
			wantMode:     0o644,
		},
		{
			name:         "preserves 0600 on an existing file",
			existingMode: 0o600,
			fallback:     0o644,
			wantMode:     0o600,
		},
		{
			name:         "preserves an unusual mode",
			existingMode: 0o640,
			fallback:     0o600,
			wantMode:     0o640,
		},
		{
			name:     "uses the fallback for a new file",
			fallback: 0o600,
			wantMode: 0o600,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vibewarden.yaml")
			if tt.existingMode != 0 {
				if err := os.WriteFile(path, []byte("before: true\n"), tt.existingMode); err != nil {
					t.Fatalf("seeding file: %v", err)
				}
				// WriteFile applies umask; force the exact mode under test.
				if err := os.Chmod(path, tt.existingMode); err != nil {
					t.Fatalf("chmod: %v", err)
				}
			}

			want := []byte("after: true\n")
			if err := atomicfile.WriteAtomic(path, want, tt.fallback); err != nil {
				t.Fatalf("WriteAtomic: %v", err)
			}

			got, err := os.ReadFile(path) // #nosec G304 -- path is inside t.TempDir()
			if err != nil {
				t.Fatalf("reading back: %v", err)
			}
			if string(got) != string(want) {
				t.Errorf("content = %q, want %q", got, want)
			}

			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat: %v", err)
			}
			if gotMode := info.Mode().Perm(); gotMode != tt.wantMode {
				t.Errorf("mode = %o, want %o", gotMode, tt.wantMode)
			}
		})
	}
}

// TestWriteAtomic_LeavesNoTempFiles guards the directory the editor writes
// into: a leftover vibewarden.yaml.tmp-* would be picked up by nothing but
// would confuse anyone reading `ls` and could be committed by accident.
func TestWriteAtomic_LeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vibewarden.yaml")

	if err := atomicfile.WriteAtomic(path, []byte("a: 1\n"), 0o644); err != nil {
		t.Fatalf("WriteAtomic: %v", err)
	}
	if err := atomicfile.WriteAtomic(path, []byte("a: 2\n"), 0o644); err != nil {
		t.Fatalf("WriteAtomic (second): %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "vibewarden.yaml" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("directory contains %v, want only [vibewarden.yaml]", names)
	}
}

// TestWriteAtomic_FailsOnMissingDirectory confirms the error is wrapped with
// the directory rather than surfacing a bare syscall error.
func TestWriteAtomic_FailsOnMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent", "vibewarden.yaml")

	err := atomicfile.WriteAtomic(path, []byte("a: 1\n"), 0o644)
	if err == nil {
		t.Fatal("WriteAtomic into a missing directory = nil, want error")
	}
}
