package ops_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/app/ops"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// ---------------------------------------------------------------------------
// Credential rotation and credential-file cleanup — ADR-115 / #1538
// ---------------------------------------------------------------------------

// fakeRotator is a test double for ports.CredentialRotator that records how
// many times rotation was requested and with which output directory.
type fakeRotator struct {
	calls      int
	capturedWD string
	err        error

	// onCall runs inside RotateCredentials so a test can observe the state of
	// the world at the moment rotation happens. It is how the ordering of the
	// destructive steps is pinned.
	onCall func()
}

func (f *fakeRotator) RotateCredentials(_ context.Context, outputDir string) error {
	f.calls++
	f.capturedWD = outputDir
	if f.onCall != nil {
		f.onCall()
	}
	return f.err
}

// kratosConfig returns a config whose generated stack contains a vibew-managed
// kratos-migrate + kratos-db pair, i.e. the shape for which a credential
// rotation has to remove the Postgres volume in the same run.
func kratosConfig() *config.Config {
	cfg := defaultConfig()
	cfg.Auth = config.AuthConfig{Mode: config.AuthModeKratos}
	cfg.Kratos.External = false
	cfg.Database.ExternalURL = ""
	return cfg
}

// Ensure fakeRotator satisfies the port at compile time.
var _ ports.CredentialRotator = (*fakeRotator)(nil)

// writeGeneratedCredentialFiles creates .credentials and .env inside the
// generated directory of the current working directory and returns their paths.
func writeGeneratedCredentialFiles(t *testing.T) (credPath, envPath string) {
	t.Helper()
	genDir := filepath.Join(".vibewarden", "generated")
	if err := os.MkdirAll(genDir, 0o750); err != nil {
		t.Fatalf("creating generated dir: %v", err)
	}
	credPath = filepath.Join(genDir, ".credentials")
	envPath = filepath.Join(genDir, ".env")
	if err := os.WriteFile(credPath, []byte("POSTGRES_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatalf("writing .credentials: %v", err)
	}
	if err := os.WriteFile(envPath, []byte("POSTGRES_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatalf("writing .env: %v", err)
	}
	return credPath, envPath
}

func assertFileAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Errorf("%s still exists, want it deleted", path)
	}
}

func assertFilePresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("%s was deleted, want it preserved: %v", path, err)
	}
}

// --- rotation on `vibew dev` -----------------------------------------------

func TestDevService_RotateCredentials_RunsOnceBeforeGeneration(t *testing.T) {
	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	fr := &fakeRotator{}
	svc := ops.NewDevServiceWithGenerator(fc, fg).WithCredentialRotator(fr)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(), defaultConfig(),
		ops.DevOptions{RotateCredentials: true}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	if fr.calls != 1 {
		t.Errorf("RotateCredentials() called %d times, want exactly 1", fr.calls)
	}
	if fr.capturedWD != ".vibewarden/generated" {
		t.Errorf("RotateCredentials() outputDir = %q, want %q", fr.capturedWD, ".vibewarden/generated")
	}
	if !fg.generateCalled {
		t.Error("Generate() must still run after rotation")
	}

	out := buf.String()
	for _, want := range []string{
		"Rotating credentials",
		".vibewarden/generated/.credentials",
		"no vibew-managed kratos-db",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rotation notice missing %q\ngot:\n%s", want, out)
		}
	}
	// `vibew dev` is starting the stack right now, so it must not tell the
	// user to wipe the volume "before the next start" — that contradiction is
	// what #1538's review flagged.
	if strings.Contains(out, "before the next") {
		t.Errorf("dev rotation notice must not defer work to 'the next start'\ngot:\n%s", out)
	}
}

// TestDevService_RotateCredentials_KratosProject_RefusedWithoutVolumeRemoval
// pins the behaviour for the scenario the flag exists for: a project whose
// kratos-db volume already holds a Postgres password. Rotating without
// removing that volume can only end in a kratos-migrate authentication
// failure, so Run refuses before touching anything and names the sequence that
// works.
func TestDevService_RotateCredentials_KratosProject_RefusedWithoutVolumeRemoval(t *testing.T) {
	tests := []struct {
		name string
		opts ops.DevOptions
	}{
		{"plain dev", ops.DevOptions{RotateCredentials: true}},
		{"rebuild without volumes", ops.DevOptions{RotateCredentials: true, Rebuild: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := &fakeCompose{}
			fg := &fakeGenerator{}
			fr := &fakeRotator{}
			svc := ops.NewDevServiceWithGenerator(fc, fg).WithCredentialRotator(fr)

			var buf bytes.Buffer
			err := svc.Run(context.Background(), kratosConfig(), tt.opts, &buf)
			if err == nil {
				t.Fatal("Run() expected an error for a rotation that cannot produce a working stack, got nil")
			}
			if !errors.Is(err, ops.ErrRotateNeedsVolumeRemoval) {
				t.Errorf("Run() error = %v, want ErrRotateNeedsVolumeRemoval", err)
			}
			if fr.calls != 0 {
				t.Errorf("RotateCredentials() called %d times on the refused path, want 0", fr.calls)
			}
			if fg.generateCalled {
				t.Error("Generate() must not run when the rotation is refused")
			}
			if fc.upCalled != 0 {
				t.Error("compose up must not run when the rotation is refused")
			}
			// The error has to carry the working one-command path, otherwise
			// the user is left to discover the ordering themselves.
			for _, want := range []string{
				"vibew dev --rebuild --volumes --rotate-credentials",
				"vibew down -v --yes",
				"destroys local auth data: users, sessions",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal missing %q\ngot:\n%s", want, err.Error())
				}
			}
		})
	}
}

// TestRebuild_Volumes_RotateCredentials_OrdersDestructiveSteps is the coverage
// for the sequence `vibew dev --rebuild --volumes --rotate-credentials`, the
// one documented path that both rotates and leaves a startable stack. It pins
// the ordering: the volumes and the stale credential files go first, and
// rotation runs afterwards, on an empty slate.
func TestRebuild_Volumes_RotateCredentials_OrdersDestructiveSteps(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &fakeCompose{}
	fg := &fakeGenerator{}

	var (
		downCallsAtRotation int
		credsPresentAtRotation,
		generateCalledAtRotation bool
	)
	fr := &fakeRotator{onCall: func() {
		downCallsAtRotation = fc.downCalled
		_, statErr := os.Stat(credPath)
		credsPresentAtRotation = statErr == nil
		generateCalledAtRotation = fg.generateCalled
	}}

	svc := ops.NewDevServiceWithGenerator(fc, fg).WithCredentialRotator(fr)
	cfg := kratosConfig()
	cfg.App.Build = "." // user-managed build: skips the rmi+build steps

	var buf bytes.Buffer
	if err := svc.Rebuild(context.Background(), cfg, ops.DevOptions{
		Rebuild:           true,
		RebuildVolumes:    true,
		RotateCredentials: true,
	}, &fakeBuilder{}, &buf); err != nil {
		t.Fatalf("Rebuild() unexpected error: %v", err)
	}

	if fr.calls != 1 {
		t.Fatalf("RotateCredentials() called %d times, want exactly 1", fr.calls)
	}
	if downCallsAtRotation != 1 {
		t.Errorf("compose.Down ran %d times before rotation, want 1: the volume must go first",
			downCallsAtRotation)
	}
	if !fc.capturedDownOpts.Volumes {
		t.Error("compose.Down must be called with Volumes: true on the --volumes path")
	}
	if credsPresentAtRotation {
		t.Error("the stale .credentials must be deleted before rotation runs")
	}
	if generateCalledAtRotation {
		t.Error("rotation must run before generation, not after")
	}
	if !fg.generateCalled {
		t.Error("Generate() must still run after rotation")
	}
	// Neither fake writes files back, so both stay gone; in production the
	// rotator rewrites .credentials and Generate rewrites .env.
	assertFileAbsent(t, credPath)
	assertFileAbsent(t, envPath)

	out := buf.String()
	for _, want := range []string{
		"Deleted .credentials and .env",
		"Rotating credentials",
		"--volumes removed the kratos-db volume in this run",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\ngot:\n%s", want, out)
		}
	}
}

func TestDevService_RotateCredentials_NotRequestedIsNoOp(t *testing.T) {
	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	fr := &fakeRotator{}
	svc := ops.NewDevServiceWithGenerator(fc, fg).WithCredentialRotator(fr)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(), defaultConfig(), ops.DevOptions{}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	if fr.calls != 0 {
		t.Errorf("RotateCredentials() called %d times without the flag, want 0", fr.calls)
	}
	if strings.Contains(buf.String(), "Rotating credentials") {
		t.Errorf("rotation warning printed without the flag:\n%s", buf.String())
	}
}

func TestDevService_RotateCredentials_NoRotatorWired_IsAnError(t *testing.T) {
	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	svc := ops.NewDevServiceWithGenerator(fc, fg)

	var buf bytes.Buffer
	err := svc.Run(context.Background(), defaultConfig(),
		ops.DevOptions{RotateCredentials: true}, &buf)
	if err == nil {
		t.Fatal("Run() expected an error when --rotate-credentials has no rotator wired, got nil")
	}
	if !errors.Is(err, ops.ErrNoCredentialRotator) {
		t.Errorf("Run() error = %v, want ErrNoCredentialRotator", err)
	}
	if fg.generateCalled {
		t.Error("Generate() must not run when rotation cannot be honoured")
	}
	if fc.upCalled != 0 {
		t.Error("compose up must not run when rotation cannot be honoured")
	}
}

func TestDevService_RotateCredentials_RotatorError_AbortsBeforeGenerate(t *testing.T) {
	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	fr := &fakeRotator{err: errors.New("disk full")}
	svc := ops.NewDevServiceWithGenerator(fc, fg).WithCredentialRotator(fr)

	var buf bytes.Buffer
	err := svc.Run(context.Background(), defaultConfig(),
		ops.DevOptions{RotateCredentials: true}, &buf)
	if err == nil {
		t.Fatal("Run() expected an error when rotation fails, got nil")
	}
	if !strings.Contains(err.Error(), "rotating credentials") {
		t.Errorf("Run() error = %q, want context about rotating credentials", err)
	}
	if fg.generateCalled {
		t.Error("Generate() must not run after a failed rotation")
	}
}

// TestDevService_Watch_DoesNotRotateOnRegeneration is the regression guard for
// the trap that motivated making rotation a one-shot pre-step: the watch loop
// regenerates on every config save, so a rotation that lived inside generation
// would rotate once per save and reproduce #1538.
func TestDevService_Watch_DoesNotRotateOnRegeneration(t *testing.T) {
	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	fw := newFakeWatcher()
	fr := &fakeRotator{}
	svc := ops.NewDevServiceWithWatcher(fc, fg, fw).WithCredentialRotator(fr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- svc.Run(ctx, defaultConfig(), ops.DevOptions{
			Watch:             true,
			ConfigPath:        "vibewarden.yaml",
			RotateCredentials: true,
		}, &buf)
	}()

	fw.ch <- struct{}{}
	close(fw.ch)

	if err := <-done; err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	if fg.generateCallCount < 2 {
		t.Fatalf("Generate() called %d times, want at least 2 (startup + change)", fg.generateCallCount)
	}
	if fr.calls != 1 {
		t.Errorf("RotateCredentials() called %d times across a watch regeneration, want exactly 1", fr.calls)
	}
}

// --- credential-file cleanup on `vibew down -v` ----------------------------

func TestDownService_Volumes_DeletesCredentialFiles(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &downCompose{result: ports.DownResult{StoppedContainers: 3, RemovedVolumes: 2}}
	svc := ops.NewDownService(fc)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(),
		ops.DownOptions{Volumes: true, Yes: true, IsTTY: true}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	assertFileAbsent(t, credPath)
	assertFileAbsent(t, envPath)

	out := buf.String()
	for _, want := range []string{
		"Stopped 3 containers and removed 2 volumes.",
		"Deleted .credentials and .env",
		"generates fresh credentials",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q\ngot:\n%s", want, out)
		}
	}
}

func TestDownService_WithoutVolumes_PreservesCredentialFiles(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &downCompose{result: ports.DownResult{StoppedContainers: 3}}
	svc := ops.NewDownService(fc)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(), ops.DownOptions{}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	assertFilePresent(t, credPath)
	assertFilePresent(t, envPath)
	if strings.Contains(buf.String(), "Deleted") {
		t.Errorf("summary must not mention deletion without --volumes:\n%s", buf.String())
	}
}

func TestDownService_Volumes_MissingCredentialFilesTolerated(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})

	fc := &downCompose{result: ports.DownResult{StoppedContainers: 1, RemovedVolumes: 1}}
	svc := ops.NewDownService(fc)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(),
		ops.DownOptions{Volumes: true, Yes: true, IsTTY: true}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "Deleted") {
		t.Errorf("summary must not claim a deletion when no files were present:\n%s", out)
	}
	if strings.Contains(out, "Warning") {
		t.Errorf("a missing credential file must not produce a warning:\n%s", out)
	}
}

// TestDownService_Volumes_NoComposeFile_DeletesNothing pins the guard against
// `vibew down -v` removing files in a directory this project never generated.
func TestDownService_Volumes_NoComposeFile_DeletesNothing(t *testing.T) {
	// nil services => no docker-compose.yml is written, so Run takes the
	// early "nothing was generated here" return.
	runInTempProjectDir(t, nil)
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &downCompose{}
	svc := ops.NewDownService(fc)

	var buf bytes.Buffer
	if err := svc.Run(context.Background(),
		ops.DownOptions{Volumes: true, Yes: true, IsTTY: true}, &buf); err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	if fc.called != 0 {
		t.Errorf("compose.Down called %d times on the no-compose-file path, want 0", fc.called)
	}
	assertFilePresent(t, credPath)
	assertFilePresent(t, envPath)
	if !strings.Contains(buf.String(), "Nothing to do") {
		t.Errorf("expected the no-op summary, got:\n%s", buf.String())
	}
}

// TestDownService_Volumes_AbortedConfirmation_DeletesNothing covers the user
// answering "n" at the prompt: neither volumes nor credential files go away.
func TestDownService_Volumes_AbortedConfirmation_DeletesNothing(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &downCompose{result: ports.DownResult{StoppedContainers: 3, RemovedVolumes: 2}}
	svc := ops.NewDownService(fc)

	var buf bytes.Buffer
	err := svc.Run(context.Background(), ops.DownOptions{
		Volumes: true,
		IsTTY:   true,
		In:      strings.NewReader("n\n"),
	}, &buf)
	if err != nil {
		t.Fatalf("Run() unexpected error: %v", err)
	}

	assertFilePresent(t, credPath)
	assertFilePresent(t, envPath)
	if !strings.Contains(buf.String(), "Aborted") {
		t.Errorf("expected the aborted summary, got:\n%s", buf.String())
	}
	// The prompt must disclose the second destructive dimension.
	if !strings.Contains(buf.String(), ".credentials and .env") {
		t.Errorf("confirmation prompt must name the credential files, got:\n%s", buf.String())
	}
}

// --- credential-file cleanup on `vibew dev --rebuild --volumes` -------------

func TestRebuild_Volumes_DeletesCredentialFiles(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	svc := ops.NewDevServiceWithGenerator(fc, fg)
	cfg := defaultConfig()
	cfg.App.Build = "." // user-managed build: skips the rmi+build steps

	var buf bytes.Buffer
	if err := svc.Rebuild(context.Background(), cfg,
		ops.DevOptions{Rebuild: true, RebuildVolumes: true}, &fakeBuilder{}, &buf); err != nil {
		t.Fatalf("Rebuild() unexpected error: %v", err)
	}

	assertFileAbsent(t, credPath)
	assertFileAbsent(t, envPath)
	if !strings.Contains(buf.String(), "Deleted .credentials and .env") {
		t.Errorf("rebuild output must name the deleted files, got:\n%s", buf.String())
	}
}

func TestRebuild_WithoutVolumes_PreservesCredentialFiles(t *testing.T) {
	runInTempProjectDir(t, []string{"vibewarden"})
	credPath, envPath := writeGeneratedCredentialFiles(t)

	fc := &fakeCompose{}
	fg := &fakeGenerator{}
	svc := ops.NewDevServiceWithGenerator(fc, fg)
	cfg := defaultConfig()
	cfg.App.Build = "."

	var buf bytes.Buffer
	if err := svc.Rebuild(context.Background(), cfg,
		ops.DevOptions{Rebuild: true}, &fakeBuilder{}, &buf); err != nil {
		t.Fatalf("Rebuild() unexpected error: %v", err)
	}

	assertFilePresent(t, credPath)
	assertFilePresent(t, envPath)
	if strings.Contains(buf.String(), "Deleted") {
		t.Errorf("rebuild without --volumes must not delete credential files, got:\n%s", buf.String())
	}
}

// --- rotation warning text -------------------------------------------------

func TestCredentialRotationWarning(t *testing.T) {
	tests := []struct {
		name      string
		outputDir string
		wantPath  string
	}{
		{"default generated dir", "", ".vibewarden/generated/.credentials"},
		{"explicit output dir", "/tmp/vw-generated", "/tmp/vw-generated/.credentials"},
		{"relative output dir", "out", "out/.credentials"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ops.CredentialRotationWarning(tt.outputDir)
			if !strings.Contains(got, tt.wantPath) {
				t.Errorf("warning missing path %q\ngot:\n%s", tt.wantPath, got)
			}
			// The recovery command must be runnable as written — no
			// bracketed placeholders anywhere in the block.
			if !strings.Contains(got, "vibew down -v --yes") {
				t.Errorf("warning missing the recovery command\ngot:\n%s", got)
			}
			if strings.ContainsAny(got, "<>") {
				t.Errorf("warning must not contain bracketed placeholders\ngot:\n%s", got)
			}
		})
	}
}

// TestDevCredentialRotationNotice covers the `vibew dev` variant of the
// rotation text. Unlike the `vibew generate` warning it must never defer work
// to "the next start": dev is starting the stack in the same invocation, so
// the two renderings deliberately differ.
func TestDevCredentialRotationNotice(t *testing.T) {
	tests := []struct {
		name           string
		outputDir      string
		volumesRemoved bool
		wantPath       string
		want           string
	}{
		{
			name:           "volumes removed in this run",
			outputDir:      "",
			volumesRemoved: true,
			wantPath:       ".vibewarden/generated/.credentials",
			want:           "--volumes removed the kratos-db volume in this run",
		},
		{
			name:           "project without a managed kratos-db",
			outputDir:      "out",
			volumesRemoved: false,
			wantPath:       "out/.credentials",
			want:           "no vibew-managed kratos-db",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ops.DevCredentialRotationNotice(tt.outputDir, tt.volumesRemoved)
			if !strings.Contains(got, tt.wantPath) {
				t.Errorf("notice missing path %q\ngot:\n%s", tt.wantPath, got)
			}
			if !strings.Contains(got, tt.want) {
				t.Errorf("notice missing %q\ngot:\n%s", tt.want, got)
			}
			if strings.Contains(got, "before the next") {
				t.Errorf("dev notice must not defer the volume wipe to the next start\ngot:\n%s", got)
			}
			if strings.ContainsAny(got, "<>") {
				t.Errorf("notice must not contain bracketed placeholders\ngot:\n%s", got)
			}
		})
	}
}
