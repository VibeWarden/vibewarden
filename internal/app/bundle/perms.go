package bundle

import "io/fs"

// DirPerm is the mode used for every directory that `vibew bundle` creates,
// except the sites/ tree the sidecar mounts (see MountedDirPerm).
//
// Bundle directories hold generated secrets (.env, .credentials), so they are
// owner-only (0700): group and other must not be able to list or traverse
// them. This is the single source of truth — do not reintroduce mode literals
// at MkdirAll call sites, because MkdirAll is a no-op on an existing directory
// and a divergent literal would make the on-disk mode depend on which call
// happens to run first.
const DirPerm fs.FileMode = 0o700

// MountedDirPerm and MountedFilePerm are the modes for the bundle paths that
// are bind-mounted into the sidecar container.
//
// Since ADR-117 the sidecar runs as uid 10001 and does not own anything in the
// bundle, which the host user created. A bind mount carries the host mode
// through unchanged, so world bits are the only ones that apply inside the
// container: 0600 config files are unreadable and a 0700 sites/ directory is
// not even traversable. That is invisible on macOS (Docker Desktop's VirtioFS
// remaps bind-mount ownership) and fatal on a deployed Linux host — the exact
// failure mode recorded in ADR-117 §7, one layer further out.
//
// These modes are a deliberate exception to DirPerm/filePerm, applied only to
// the mounted paths: vibewarden.yaml (single-app), sites/ with its per-site
// subdirectories and their vibewarden.yaml (multi-app), and .sidecar/global.yaml.
// Generated configs hold `${ENV}` references, never resolved secrets, so making
// them world-readable discloses nothing; .env, .credentials and the compose
// files stay owner-only.
const (
	MountedDirPerm  fs.FileMode = 0o755
	MountedFilePerm fs.FileMode = 0o644
)
