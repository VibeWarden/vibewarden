// Package ports defines the interfaces (ports) for VibeWarden's hexagonal architecture.
package ports

import (
	"context"

	"github.com/vibewarden/vibewarden/internal/domain/generate"
)

// CredentialGenerator generates cryptographically secure random credentials.
// Implementations must use crypto/rand for all randomness.
type CredentialGenerator interface {
	// Generate creates a new set of random credentials.
	Generate(ctx context.Context) (*generate.GeneratedCredentials, error)
}

// CredentialStore persists and retrieves generated credentials.
// The store is responsible for file permissions and atomic writes.
type CredentialStore interface {
	// Write persists credentials to the backing store. Overwrites any existing data.
	Write(ctx context.Context, creds *generate.GeneratedCredentials, outputDir string) error

	// Read loads previously generated credentials. Returns os.ErrNotExist if none.
	Read(ctx context.Context, outputDir string) (*generate.GeneratedCredentials, error)
}

// CredentialRotator forces a fresh set of credentials for a generated stack.
//
// It exists as a port of its own so that rotation stays a one-shot operation
// invoked explicitly before generation. Threading a rotation flag through
// ConfigGenerator.Generate would re-rotate on every regeneration performed by
// `vibew dev --watch`, which is the defect ADR-115 fixes.
//
// Implemented by the generate application service and consumed by the dev
// application service.
type CredentialRotator interface {
	// RotateCredentials replaces every stored credential with a freshly
	// generated value under outputDir. It is the only operation that
	// intentionally discards existing credentials.
	RotateCredentials(ctx context.Context, outputDir string) error
}
