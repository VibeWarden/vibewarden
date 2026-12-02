// Package fsnotify implements the ports.ConfigWatcher interface using the
// fsnotify library for cross-platform file system notifications.
package fsnotify

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/vibewarden/vibewarden/internal/ports"
)

const defaultDebounce = 500 * time.Millisecond

// Watcher implements ports.ConfigWatcher using fsnotify.
// It debounces rapid file change events and signals on the returned channel.
type Watcher struct {
	debounce time.Duration
	logger   *slog.Logger
}

// Watcher is the single ports.ConfigWatcher implementation: both `vibew serve`
// and `vibew dev --watch` use it, so the atomic-replace guarantee in the port
// doc comment holds for every watch in the binary.
var _ ports.ConfigWatcher = (*Watcher)(nil)

// NewWatcher creates a Watcher with the given logger and optional configuration.
// If no WithDebounce option is supplied the debounce duration defaults to 500ms.
func NewWatcher(logger *slog.Logger, opts ...ports.ConfigWatcherOption) *Watcher {
	o := &ports.ConfigWatcherOptions{
		Debounce: defaultDebounce,
	}
	for _, opt := range opts {
		opt(o)
	}
	return &Watcher{
		debounce: o.Debounce,
		logger:   logger,
	}
}

// Watch implements ports.ConfigWatcher.Watch.
// It watches the file at path and sends on the returned channel each time a
// Write or Create event is detected, after debouncing rapid changes.
//
// The watch is placed on both the file and its containing directory, because
// neither alone is sufficient:
//
//   - fsnotify watches an inode, so a watch on the file alone goes permanently
//     deaf the moment the file is replaced by an atomic rename — which is how
//     editors, `vibew add` and host-side tooling write vibewarden.yaml. This is
//     why single-site hot reload appeared not to work at all (#1519). The
//     directory watch catches the rename-into-place, and the file watch is
//     re-armed on the new inode.
//   - a directory watch alone misses writes to a single-file bind mount (the
//     `./vibewarden.yaml:/etc/vibewarden/vibewarden.yaml` mount in the generated
//     docker-compose.yml): the directory belongs to the container and never
//     sees the host's write to the mounted inode. The file watch catches those.
//
// Directory events for sibling files are filtered out by name.
//
// The returned channel is closed when ctx is cancelled or an unrecoverable
// error occurs. Watch returns an error only if the watcher cannot be
// initialised (e.g. the path does not exist).
func (w *Watcher) Watch(ctx context.Context, path string) (<-chan struct{}, error) {
	dir := filepath.Dir(path)
	target := filepath.Base(path)

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("creating fsnotify watcher: %w", err)
	}

	if err := fw.Add(path); err != nil {
		_ = fw.Close()
		return nil, fmt.Errorf("watching config file %q: %w", path, err)
	}

	if err := fw.Add(dir); err != nil {
		_ = fw.Close()
		return nil, fmt.Errorf("watching config directory %q: %w", dir, err)
	}

	ch := make(chan struct{}, 1)
	// fired carries debounce-timer expiries from the time.AfterFunc goroutine
	// into the watch loop. Only the watch goroutine ever sends on or closes
	// ch, so a timer callback can never race with that close. fired is
	// buffered and never closed, so a callback that runs after shutdown is
	// harmless: it either fills the buffer or drops the duplicate.
	fired := make(chan struct{}, 1)

	go func() {
		defer close(ch)
		defer func() {
			if closeErr := fw.Close(); closeErr != nil {
				w.logger.Warn("closing fsnotify watcher", slog.String("error", closeErr.Error()))
			}
		}()

		var timer *time.Timer
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()

		for {
			select {
			case <-ctx.Done():
				return

			case <-fired:
				select {
				case ch <- struct{}{}:
				default:
					// A signal is already pending; drop the duplicate.
				}

			case event, ok := <-fw.Events:
				if !ok {
					w.logger.Error("fsnotify events channel closed unexpectedly")
					return
				}

				// The watch covers the whole directory, so ignore events for
				// sibling files (editor swap files, dotfiles, bundles).
				if filepath.Base(event.Name) != target {
					continue
				}

				// The target was replaced or removed, so the watch on the old
				// inode is stale. Re-arm it on whatever is at the path now so
				// later in-place writes are still observed. Best effort: the
				// file is legitimately absent after a Remove, and the pending
				// directory watch will pick up its recreation.
				if event.Has(fsnotify.Create) || event.Has(fsnotify.Rename) || event.Has(fsnotify.Remove) {
					if addErr := fw.Add(path); addErr != nil {
						w.logger.Debug("could not re-arm config file watch",
							slog.String("path", path),
							slog.String("error", addErr.Error()),
						)
					}
				}

				// Create covers rename-into-place; Write covers in-place edits.
				// Remove and Rename of the target are deliberately not treated
				// as changes: the file is absent at that instant and a reload
				// would only fail. The Create that completes the replacement
				// triggers the reload instead.
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) {
					w.logger.Debug("config file change detected, starting debounce timer",
						slog.String("path", event.Name),
						slog.String("op", event.Op.String()),
					)

					if timer != nil {
						timer.Stop()
					}
					// AfterFunc runs in a separate goroutine after the debounce
					// window. It only ever touches `fired`, never `ch`, so it
					// cannot send on a closed channel once the watch loop exits.
					timer = time.AfterFunc(w.debounce, func() {
						select {
						case fired <- struct{}{}:
						default:
							// An expiry is already pending; drop the duplicate.
						}
					})
				}

			case watchErr, ok := <-fw.Errors:
				if !ok {
					w.logger.Error("fsnotify errors channel closed unexpectedly")
					return
				}
				// Watcher errors are transient on most systems (e.g. spurious
				// EINTR on Linux). Log at WARN and continue watching.
				w.logger.Warn("fsnotify watcher error", slog.String("error", watchErr.Error()))
			}
		}
	}()

	return ch, nil
}
