// Package atomicfile writes files atomically (temp file + rename) while
// preserving the mode of the file being replaced.
//
// Mode preservation is the whole point. An in-place editor that replaces a
// file through tmp+rename silently replaces its mode too, so a 0644
// vibewarden.yaml written by `vibew init` became 0600 the first time the user
// ran `vibew add <plugin>`. Since ADR-117 the sidecar runs as uid 10001, and a
// 0600 host-owned bind mount is unreadable to it: the sidecar could no longer
// read its own config on any Linux host. (It still read fine on macOS, where
// Docker Desktop's VirtioFS remaps bind-mount ownership — which is exactly why
// the bug survived so long.)
package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteAtomic writes data to path via a temp file in the same directory
// followed by a rename, so a reader never observes a half-written file.
//
// When path already exists its mode is preserved; otherwise fallback is used.
// Ownership is not preserved: a process cannot chown a file to another user
// without privileges, and every caller here edits a file it already owns.
func WriteAtomic(path string, data []byte, fallback os.FileMode) error {
	mode := fallback
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()

	// From here on every failure path removes the temp file, so a failed write
	// never litters the project directory with .tmp-* leftovers.
	cleanup := func(cause error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return cause
	}

	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("writing temp file: %w", err))
	}
	// CreateTemp always makes the file 0600; apply the target mode explicitly
	// so the rename lands with the right bits and no window exists where the
	// final path is more permissive than intended.
	if err := tmp.Chmod(mode); err != nil {
		return cleanup(fmt.Errorf("setting mode %o on temp file: %w", mode.Perm(), err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("closing temp file: %w", err)
	}

	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("renaming temp file onto %s: %w", path, err)
	}
	return nil
}
