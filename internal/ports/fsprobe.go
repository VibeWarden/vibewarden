package ports

import (
	"context"
	"errors"
)

// FSProbe answers whether the running process can actually use a filesystem
// path, as opposed to whether the path merely exists. Since ADR-117 the
// sidecar runs as uid 10001, so a volume or bind mount created by an earlier
// root-owned deployment can be present and still be unusable.
//
// Implementations must answer by attempting the operation (create a probe
// file, open the file), never by comparing mode bits against the effective
// uid: mode arithmetic gets supplementary groups, ACLs, and remapping volume
// drivers wrong.
type FSProbe interface {
	// ProbeWritableDir reports whether dir exists and the current process can
	// create files in it. It creates and removes a probe file, leaving no
	// trace on success. Returns ErrProbeDirMissing when dir does not exist,
	// ErrProbeNotWritable when it exists but cannot be written to.
	ProbeWritableDir(ctx context.Context, dir string) error

	// ProbeReadableFile reports whether path exists and the current process
	// can read it. Returns ErrProbeFileMissing when path does not exist,
	// ErrProbeNotReadable when it exists but cannot be opened for reading.
	ProbeReadableFile(ctx context.Context, path string) error
}

// Sentinel errors for FSProbe implementations. Callers distinguish "the path
// is not there" from "the path is there and belongs to someone else", because
// only the second one is fixed by a chown.
var (
	// ErrProbeDirMissing is returned when the probed directory does not exist
	// and could not be created.
	ErrProbeDirMissing = errors.New("directory does not exist")

	// ErrProbeNotWritable is returned when the probed directory exists but the
	// current process cannot create files in it.
	ErrProbeNotWritable = errors.New("directory is not writable by the current user")

	// ErrProbeFileMissing is returned when the probed file does not exist.
	ErrProbeFileMissing = errors.New("file does not exist")

	// ErrProbeNotReadable is returned when the probed file exists but the
	// current process cannot open it for reading.
	ErrProbeNotReadable = errors.New("file is not readable by the current user")
)
