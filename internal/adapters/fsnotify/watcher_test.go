package fsnotify_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	fsnotifyadapter "github.com/vibewarden/vibewarden/internal/adapters/fsnotify"
	"github.com/vibewarden/vibewarden/internal/ports"
)

func TestWatcher_DetectsWriteEvent(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

	if err := os.WriteFile(cfgPath, []byte("initial: true\n"), 0644); err != nil {
		t.Fatalf("creating config file: %v", err)
	}

	watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(50*time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := watcher.Watch(ctx, cfgPath)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// Write a change to the file.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(cfgPath, []byte("updated: true\n"), 0644); err != nil {
		t.Fatalf("writing config update: %v", err)
	}

	select {
	case _, ok := <-ch:
		if !ok {
			t.Fatal("channel was closed instead of receiving signal")
		}
		// Received signal as expected.
	case <-ctx.Done():
		t.Fatal("timeout: no signal received after file write")
	}
}

func TestWatcher_Debounce(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

	if err := os.WriteFile(cfgPath, []byte("v: 1\n"), 0644); err != nil {
		t.Fatalf("creating config file: %v", err)
	}

	const debounce = 150 * time.Millisecond
	watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(debounce))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := watcher.Watch(ctx, cfgPath)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// Write multiple rapid changes.
	for i := range 5 {
		time.Sleep(10 * time.Millisecond)
		if err := os.WriteFile(cfgPath, []byte("v: "+string(rune('1'+i))+"\n"), 0644); err != nil {
			t.Fatalf("writing change %d: %v", i, err)
		}
	}

	// Wait for debounce window plus a small buffer.
	time.Sleep(debounce + 100*time.Millisecond)

	// Count signals received.
	count := 0
drain:
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				break drain
			}
			count++
		default:
			break drain
		}
	}

	if count == 0 {
		t.Error("expected at least one signal, got none")
	}
	// Debouncing should collapse multiple writes into at most a few signals.
	// We allow up to 2 to account for timer races, but not 5.
	if count > 2 {
		t.Errorf("debounce failed: received %d signals for 5 rapid writes, want <= 2", count)
	}
}

func TestWatcher_ContextCancellation(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

	if err := os.WriteFile(cfgPath, []byte("v: 1\n"), 0644); err != nil {
		t.Fatalf("creating config file: %v", err)
	}

	watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(50*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())

	ch, err := watcher.Watch(ctx, cfgPath)
	if err != nil {
		cancel()
		t.Fatalf("Watch: %v", err)
	}

	cancel()

	// Channel should close after context cancellation.
	// A spurious signal before close is acceptable; we drain until closed.
	select {
	case <-ch:
		// Signal or close received; fall through to drain loop below.
	case <-time.After(3 * time.Second):
		t.Fatal("timeout: no activity on channel after context cancellation")
	}

	// Drain until closed.
	timeout := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return // channel closed as expected
			}
		case <-timeout:
			t.Fatal("timeout waiting for channel to close after context cancellation")
		}
	}
}

// TestWatcher_CancelDuringDebounce stresses the window where the debounce
// timer expires at the same moment the watch loop shuts down. The timer
// callback must never touch the signal channel the watch goroutine closes,
// otherwise the run panics with "send on closed channel" under -race.
func TestWatcher_CancelDuringDebounce(t *testing.T) {
	const (
		iterations = 50
		debounce   = 20 * time.Millisecond
	)

	for i := range iterations {
		func() {
			tmpDir := t.TempDir()
			cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

			if err := os.WriteFile(cfgPath, []byte("v: 1\n"), 0644); err != nil {
				t.Fatalf("iteration %d: creating config file: %v", i, err)
			}

			watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(debounce))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ch, err := watcher.Watch(ctx, cfgPath)
			if err != nil {
				t.Fatalf("iteration %d: Watch: %v", i, err)
			}

			if err := os.WriteFile(cfgPath, []byte("v: 2\n"), 0644); err != nil {
				t.Fatalf("iteration %d: writing config update: %v", i, err)
			}

			// Cancel around the moment the debounce timer expires.
			time.Sleep(debounce)
			cancel()

			// Drain until the watcher closes the channel.
			deadline := time.After(3 * time.Second)
			for open := true; open; {
				select {
				case _, ok := <-ch:
					if !ok {
						open = false
					}
				case <-deadline:
					t.Fatalf("iteration %d: timeout waiting for channel to close", i)
				}
			}

			// Give any straggling timer callback a chance to run now that the
			// channel is closed.
			time.Sleep(2 * debounce)
		}()
	}
}

// TestWatcher_DetectsAtomicReplace covers the single-site hot-reload regression
// from #1519: editors, `vibew add` and host-side tooling write vibewarden.yaml
// by renaming a temp file over it, which changes the inode. A watch placed on
// the file itself misses the replacement and every later edit.
func TestWatcher_DetectsAtomicReplace(t *testing.T) {
	tests := []struct {
		name string
		// replace mutates the config file at cfgPath and returns an error on
		// failure. Each variant models a different real-world writer.
		replace func(dir, cfgPath string) error
	}{
		{
			name: "rename over target",
			replace: func(dir, cfgPath string) error {
				tmp := filepath.Join(dir, ".vibewarden.yaml.tmp")
				if err := os.WriteFile(tmp, []byte("v: 2\n"), 0o644); err != nil {
					return err
				}
				return os.Rename(tmp, cfgPath)
			},
		},
		{
			name: "remove then recreate",
			replace: func(_, cfgPath string) error {
				if err := os.Remove(cfgPath); err != nil {
					return err
				}
				return os.WriteFile(cfgPath, []byte("v: 3\n"), 0o644)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

			if err := os.WriteFile(cfgPath, []byte("v: 1\n"), 0o644); err != nil {
				t.Fatalf("creating config file: %v", err)
			}

			watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(50*time.Millisecond))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			ch, err := watcher.Watch(ctx, cfgPath)
			if err != nil {
				t.Fatalf("Watch: %v", err)
			}

			time.Sleep(20 * time.Millisecond)
			if err := tt.replace(tmpDir, cfgPath); err != nil {
				t.Fatalf("replacing config file: %v", err)
			}

			select {
			case _, ok := <-ch:
				if !ok {
					t.Fatal("channel was closed instead of receiving signal")
				}
			case <-ctx.Done():
				t.Fatal("timeout: no signal received after config file was replaced")
			}

			// A second edit after the replacement must still be observed: the
			// watch must not be bound to the original inode.
			if err := os.WriteFile(cfgPath, []byte("v: 4\n"), 0o644); err != nil {
				t.Fatalf("writing follow-up change: %v", err)
			}

			select {
			case _, ok := <-ch:
				if !ok {
					t.Fatal("channel was closed instead of receiving follow-up signal")
				}
			case <-ctx.Done():
				t.Fatal("timeout: no signal received for edit after replacement")
			}
		})
	}
}

// TestWatcher_IgnoresSiblingFiles verifies that watching the containing
// directory does not turn unrelated writes in that directory into reloads.
func TestWatcher_IgnoresSiblingFiles(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "vibewarden.yaml")

	if err := os.WriteFile(cfgPath, []byte("v: 1\n"), 0o644); err != nil {
		t.Fatalf("creating config file: %v", err)
	}

	const debounce = 50 * time.Millisecond
	watcher := fsnotifyadapter.NewWatcher(slog.Default(), ports.WithDebounce(debounce))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := watcher.Watch(ctx, cfgPath)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	time.Sleep(20 * time.Millisecond)
	for _, name := range []string{"docker-compose.yml", ".vibewarden.yaml.swp", "kratos.yml"} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte("noise\n"), 0o644); err != nil {
			t.Fatalf("writing sibling %s: %v", name, err)
		}
	}

	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("received reload signal for a sibling file write")
		}
		t.Fatal("channel closed unexpectedly")
	case <-time.After(debounce + 200*time.Millisecond):
		// No signal: correct.
	}
}

func TestWatcher_NonExistentFile(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		name string
		path string
	}{
		{"missing directory", "/does/not/exist/vibewarden.yaml"},
		{"missing file in existing directory", filepath.Join(tmpDir, "vibewarden.yaml")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			watcher := fsnotifyadapter.NewWatcher(slog.Default())

			_, err := watcher.Watch(context.Background(), tt.path)
			if err == nil {
				t.Fatalf("Watch(%q) = nil error, want error for non-existent file", tt.path)
			}
		})
	}
}
