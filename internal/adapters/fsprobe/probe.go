// Package fsprobe implements ports.FSProbe against the local filesystem.
//
// It answers writability and readability by performing the operation rather
// than by reasoning about mode bits: supplementary groups, ACLs and volume
// drivers that remap ownership (Docker Desktop's VirtioFS, for one) all make
// mode arithmetic lie. Attempting the operation is the only answer that
// matches what the sidecar will experience a second later.
package fsprobe

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/vibewarden/vibewarden/internal/ports"
)

// probeDirPerm is the mode used when the probed directory has to be created.
// It matches the 0700 the image applies to /root/.local/share/caddy: cert
// material must not be world-readable.
const probeDirPerm = os.FileMode(0o700)

// Probe is the local-filesystem implementation of ports.FSProbe.
// It holds no state and is safe for concurrent use.
type Probe struct{}

// New returns a Probe.
func New() Probe { return Probe{} }

// ProbeWritableDir creates and removes a probe file in dir. When dir does not
// exist it is created first (with mode 0700), mirroring what certmagic does on
// first run — a missing storage directory is normal on a fresh volume and must
// not be reported as a permission problem.
func (Probe) ProbeWritableDir(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir == "" {
		return fmt.Errorf("probing directory: %w", ports.ErrProbeDirMissing)
	}

	info, statErr := os.Stat(dir)
	switch {
	case errors.Is(statErr, fs.ErrNotExist):
		if mkErr := os.MkdirAll(dir, probeDirPerm); mkErr != nil {
			if errors.Is(mkErr, fs.ErrPermission) {
				return fmt.Errorf("creating %s: %w", dir, ports.ErrProbeNotWritable)
			}
			return fmt.Errorf("creating %s (%v): %w", dir, mkErr, ports.ErrProbeDirMissing)
		}
	case statErr != nil:
		if errors.Is(statErr, fs.ErrPermission) {
			return fmt.Errorf("stat %s: %w", dir, ports.ErrProbeNotWritable)
		}
		return fmt.Errorf("stat %s: %w", dir, statErr)
	case !info.IsDir():
		return fmt.Errorf("%s is not a directory: %w", dir, ports.ErrProbeNotWritable)
	}

	f, err := os.CreateTemp(dir, ".vibewarden-probe-*")
	if err != nil {
		return fmt.Errorf("writing a probe file in %s: %w", dir, ports.ErrProbeNotWritable)
	}
	name := f.Name()
	if closeErr := f.Close(); closeErr != nil {
		_ = os.Remove(name)
		return fmt.Errorf("closing probe file in %s: %w", dir, closeErr)
	}
	if rmErr := os.Remove(name); rmErr != nil {
		return fmt.Errorf("removing probe file %s: %w", name, rmErr)
	}
	return nil
}

// ProbeReadableFile opens path for reading and closes it again.
func (Probe) ProbeReadableFile(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if path == "" {
		return fmt.Errorf("probing file: %w", ports.ErrProbeFileMissing)
	}

	f, err := os.Open(path) //nolint:gosec // path comes from the operator's own tls.cert_path/key_path
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("opening %s: %w", path, ports.ErrProbeFileMissing)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("opening %s: %w", path, ports.ErrProbeNotReadable)
	case err != nil:
		return fmt.Errorf("opening %s: %w", path, err)
	}
	if closeErr := f.Close(); closeErr != nil {
		return fmt.Errorf("closing %s: %w", path, closeErr)
	}
	return nil
}
