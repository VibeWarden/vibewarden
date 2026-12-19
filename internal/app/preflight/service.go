// Package preflight checks, at startup, that the filesystem paths the sidecar
// needs are actually usable by the user the process runs as.
//
// Since ADR-117 the published image runs as uid 10001. A deployment created on
// v0.24.x left its cert volume owned by root, and a hand-rolled compose file,
// a Helm chart or `vibew eject` output has no `vibewarden-init` service to fix
// that. Without this check the failure surfaces deep inside certmagic, after
// an ACME round trip, as a permission error on a path the operator never
// typed. With it, startup stops before any ACME traffic and prints the one
// command that fixes it.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// RuntimeUID is the uid the published image runs as (ADR-117). It appears in
// the remediation command, so it must stay in step with the `USER` line in
// Dockerfile and Dockerfile.goreleaser and with the compose templates'
// vibewarden-init service.
const RuntimeUID = "10001"

// ErrPathUnusable is the sentinel wrapped by every preflight failure, so
// callers can branch on "the environment is wrong" without string matching.
var ErrPathUnusable = errors.New("required path is not usable by the current user")

// PathError describes a single unusable path together with the remediation
// for it. The message is the user-facing output: it names the euid the
// process runs as, because "permission denied" without that is unactionable
// when the whole point is that the uid changed.
type PathError struct {
	// Path is the path that could not be used.
	Path string
	// Purpose is what the sidecar needs the path for, e.g. "TLS certificate storage".
	Purpose string
	// EUID is the effective uid of the running process.
	EUID int
	// Remediation is the exact command that fixes the problem.
	Remediation string
	// Err is the underlying probe error.
	Err error
}

// Error implements the error interface.
func (e *PathError) Error() string {
	return fmt.Sprintf(
		"%s at %s is not usable by uid %d: %v\n\nTo fix, align the volume's ownership with the image's user:\n    %s",
		e.Purpose, e.Path, e.EUID, e.Err, e.Remediation,
	)
}

// Unwrap returns both the probe error and ErrPathUnusable so errors.Is matches
// the sentinel and the specific ports.ErrProbe* cause.
func (e *PathError) Unwrap() []error { return []error{e.Err, ErrPathUnusable} }

// Service runs the startup filesystem preflight. It is stateless and safe for
// concurrent use.
type Service struct {
	probe             ports.FSProbe
	defaultStorageDir string
	logger            *slog.Logger
	euid              func() int
}

// NewService creates a Service.
//
// defaultStorageDir is the directory Caddy would use when tls.storage_path is
// empty (the caddy adapter's DefaultStorageDir). It is injected rather than
// computed here so that the application layer does not import Caddy.
func NewService(probe ports.FSProbe, defaultStorageDir string, logger *slog.Logger) *Service {
	return &Service{
		probe:             probe,
		defaultStorageDir: defaultStorageDir,
		logger:            logger,
		euid:              os.Geteuid,
	}
}

// WithEUID returns a copy of the Service reporting euid instead of the real
// one. Used in tests to make the error message deterministic.
func (s *Service) WithEUID(fn func() int) *Service {
	cp := *s
	cp.euid = fn
	return &cp
}

// CheckTLSPaths verifies that the paths TLS needs are usable before anything
// touches ACME:
//
//   - the effective certificate-storage directory must be writable, unless the
//     certificates come from outside (tls.provider: external);
//   - tls.cert_path and tls.key_path, when set, must be readable.
//
// It is a no-op when TLS is disabled. The returned error is a *PathError
// carrying the remediation command; it wraps ErrPathUnusable.
func (s *Service) CheckTLSPaths(ctx context.Context, cfg *config.Config) error {
	if cfg == nil || !cfg.TLS.Enabled {
		return nil
	}

	// External certificates are supplied by the operator and never written by
	// the sidecar, so the storage directory is irrelevant in that mode.
	if cfg.TLS.Provider != "external" {
		dir := cfg.TLS.StoragePath
		if dir == "" {
			dir = s.defaultStorageDir
		}
		if dir == "" {
			s.logger.Debug("no certificate storage directory resolved, skipping writability preflight")
		} else if err := s.probe.ProbeWritableDir(ctx, dir); err != nil {
			return s.pathError(dir, "TLS certificate storage", volumeRemediation(), err)
		}
	}

	for _, f := range []struct {
		path    string
		purpose string
	}{
		{cfg.TLS.CertPath, "TLS certificate file (tls.cert_path)"},
		{cfg.TLS.KeyPath, "TLS private key file (tls.key_path)"},
	} {
		if f.path == "" {
			continue
		}
		if err := s.probe.ProbeReadableFile(ctx, f.path); err != nil {
			return s.pathError(f.path, f.purpose, fileRemediation(f.path), err)
		}
	}

	return nil
}

// pathError builds the PathError and logs it, so the failure is visible in the
// structured log as well as in the fatal error returned to the caller.
func (s *Service) pathError(path, purpose, remediation string, cause error) error {
	err := &PathError{
		Path:        path,
		Purpose:     purpose,
		EUID:        s.euid(),
		Remediation: remediation,
		Err:         cause,
	}
	s.logger.Error("startup preflight failed",
		slog.String("path", path),
		slog.String("purpose", purpose),
		slog.Int("euid", err.EUID),
		slog.String("remediation", remediation),
		slog.String("error", cause.Error()),
	)
	return err
}

// volumeRemediation is the fix for the common case: a cert volume created by a
// root-owned v0.24.x deployment. <project> is a template placeholder — compose
// prefixes volume names with the project (directory) name, which this process
// cannot know from inside the container.
func volumeRemediation() string {
	return "docker run --rm -v <project>_vibewarden-data:/data alpine " +
		"chown -R " + RuntimeUID + ":" + RuntimeUID + " /data" +
		"\n\nGenerated stacks do this automatically via the vibewarden-init service; " +
		"hand-written compose files, Helm charts and `vibew eject` output do not."
}

// fileRemediation is the fix for an operator-supplied cert or key file that the
// sidecar cannot read — typically a 0600 root-owned file bind-mounted in under
// tls.provider: external.
func fileRemediation(path string) string {
	return "chown " + RuntimeUID + " " + path + "   # on the host, then recreate the container"
}
