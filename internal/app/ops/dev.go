// Package ops contains application services for operational commands
// (dev, status, doctor).
package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// buildInstructionsByLang maps known language identifiers (detected from common
// project files) to human-readable build command examples.
var buildInstructionsByLang = map[string]string{
	"go":         "go build -o bin/<project> ./cmd/<project> && vibew build",
	"kotlin":     "./gradlew buildFatJar && vibew build",
	"typescript": "npm run build && vibew build",
	"node":       "npm run build && vibew build",
}

const generatedOutputDir = ".vibewarden/generated"

// sidecarServiceName is the Compose service name for the VibeWarden sidecar
// as defined in the generated docker-compose.yml template.
const sidecarServiceName = "vibewarden"

// SidecarSettleDuration is the time to wait after compose up before checking
// whether the sidecar container is still running. It is a package-level
// variable so that tests can override it to avoid real delays.
var SidecarSettleDuration = 5 * time.Second

// MaxContainerAge is the maximum allowed age of an app container before it is
// considered stale and automatically rebuilt. It is a package-level variable so
// that tests can override it without real delays.
var MaxContainerAge = 12 * time.Hour

// NowFunc is the clock function used by freshness checks. It is a package-level
// variable so that tests can inject a deterministic time without real delays.
var NowFunc = time.Now

// appServiceName is the Compose service name for the user's app as defined in
// the generated docker-compose.yml template.
const appServiceName = "app"

// DevService orchestrates the "vibew dev" use case.
// It optionally generates runtime configuration files from vibewarden.yaml
// before starting the Docker Compose stack and can watch the config file for
// changes when --watch is enabled.
type DevService struct {
	compose        ports.ComposeRunner
	generator      ports.ConfigGenerator    // optional; nil disables generation
	watcher        ports.ConfigWatcher      // optional; nil disables file watching
	imageChecker   ports.DockerImageChecker // optional; nil disables pre-flight image check
	imageInspector ports.ImageInspector     // optional; nil disables project-root identity check
	imageRemover   ports.DockerImageRemover // optional; nil disables image removal on --rebuild
	credRotator    ports.CredentialRotator  // optional; nil makes --rotate-credentials an error
}

// NewDevService creates a new DevService without config generation or file watching.
// Use NewDevServiceWithGenerator to enable automatic config generation.
// Use NewDevServiceWithWatcher to also enable config-file watching.
func NewDevService(compose ports.ComposeRunner) *DevService {
	return &DevService{compose: compose}
}

// NewDevServiceWithGenerator creates a DevService that calls generator.Generate
// before starting the compose stack.
func NewDevServiceWithGenerator(compose ports.ComposeRunner, generator ports.ConfigGenerator) *DevService {
	return &DevService{compose: compose, generator: generator}
}

// NewDevServiceWithWatcher creates a DevService that generates config before
// starting the stack and watches the config file for changes, re-generating and
// restarting on each debounced change event.
func NewDevServiceWithWatcher(compose ports.ComposeRunner, generator ports.ConfigGenerator, watcher ports.ConfigWatcher) *DevService {
	return &DevService{compose: compose, generator: generator, watcher: watcher}
}

// WithImageChecker attaches a DockerImageChecker to the DevService.
// When set, Run performs a pre-flight check that the app service image exists
// locally before starting the compose stack.
func (s *DevService) WithImageChecker(checker ports.DockerImageChecker) *DevService {
	s.imageChecker = checker
	return s
}

// WithImageInspector attaches a ports.ImageInspector to the DevService.
// When set, Run performs a project-root identity check after the image-existence
// pre-flight and blocks with an actionable error when the image was built from a
// different project (ADR-100). When nil, the identity check is skipped entirely
// (used by tests that do not need this check).
func (s *DevService) WithImageInspector(inspector ports.ImageInspector) *DevService {
	s.imageInspector = inspector
	return s
}

// WithImageRemover attaches a ports.DockerImageRemover to the DevService.
// When set, Rebuild invokes Remove before calling BuildService.Run so the
// daemon always builds a fresh image. When nil, Rebuild skips the rmi step
// (primarily for testing without a Docker daemon).
func (s *DevService) WithImageRemover(remover ports.DockerImageRemover) *DevService {
	s.imageRemover = remover
	return s
}

// WithCredentialRotator attaches a ports.CredentialRotator to the DevService.
// When set, Run honours DevOptions.RotateCredentials by rotating exactly once
// before any config generation. When nil, passing the flag is an error rather
// than a silent no-op.
func (s *DevService) WithCredentialRotator(rotator ports.CredentialRotator) *DevService {
	s.credRotator = rotator
	return s
}

// DevOptions holds options for the dev command.
type DevOptions struct {
	// Watch enables file-system watching of vibewarden.yaml.  When true,
	// any write to the config file triggers a regenerate + compose restart
	// cycle after a 500 ms debounce window.  Requires a ConfigWatcher to be
	// wired into the DevService.
	Watch bool

	// ConfigPath is the path to vibewarden.yaml that should be watched.
	// When empty the default "./vibewarden.yaml" is used.
	ConfigPath string

	// DetectedLang is the programming language detected in the project directory
	// (e.g. "go", "kotlin", "typescript"). When non-empty it is used to provide
	// language-specific build instructions in the pre-flight image-missing error.
	DetectedLang string

	// Verbose streams the full docker compose stderr to the user during
	// successful startup. When false, compose stderr is suppressed unless
	// docker compose up fails, in which case the captured stderr is always
	// surfaced so users can see the actual build error.
	Verbose bool

	// Rebuild triggers the stop → rmi → build → start sequence instead of a
	// plain compose-up. It is the recovery path for #1219's image-identity
	// mismatch block. Mutually exclusive with Watch.
	Rebuild bool

	// RebuildVolumes controls whether named volumes are also removed during
	// the compose-down step of the rebuild sequence. Requires Rebuild to be
	// true. Equivalent to `vibew down --volumes` but scoped to the rebuild
	// path; passing the flag itself is the affirmative opt-in (no second
	// interactive prompt).
	RebuildVolumes bool

	// RotateCredentials forces a fresh set of generated credentials before the
	// stack is started. It is the explicit opt-in out of the reuse behaviour
	// introduced by ADR-115; passing the flag is itself the affirmative
	// confirmation (no interactive prompt, so non-interactive use still works).
	// Rotation happens exactly once per Run, never inside the watch loop.
	//
	// On a project that runs a vibew-managed kratos-db, rotating without
	// removing that volume in the same run cannot produce a working stack, so
	// Run refuses unless Rebuild and RebuildVolumes are also set — the
	// `vibew dev --rebuild --volumes --rotate-credentials` path.
	RotateCredentials bool
}

// Run generates runtime config files (when a generator is configured), then
// starts the Docker Compose stack and prints the service URLs.
// The cfg is used to derive service addresses for the post-start summary.
// When opts.Watch is true and a ConfigWatcher is wired, Run also starts the
// watch loop and blocks until ctx is cancelled.
func (s *DevService) Run(ctx context.Context, cfg *config.Config, opts DevOptions, out io.Writer) error {
	fmt.Fprintln(out, "Starting VibeWarden dev environment...")

	// Warn when letsencrypt is configured in dev mode — ACME challenges will
	// fail on localhost since the server is not publicly reachable.
	if cfg.TLS.Enabled && cfg.TLS.Provider == "letsencrypt" {
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Warning: tls.provider is 'letsencrypt' -- ACME HTTP-01 challenges require a")
		fmt.Fprintln(out, "publicly reachable server. Local dev will use self-signed certificates instead.")
		fmt.Fprintln(out, "Set tls.provider: self-signed to suppress this warning.")
		fmt.Fprintln(out, "")
	}

	// Credential rotation is a one-shot pre-step, deliberately performed here
	// and not inside resolveComposeFile or watchLoop: those regenerate on every
	// config save, so a rotation that lived inside generation would rotate once
	// per keystroke-save and reproduce the stale-volume bug ADR-115 fixes.
	if err := s.rotateCredentialsOnce(ctx, cfg, opts, out); err != nil {
		return err
	}

	// Determine the compose file path to use.
	composeFile, err := s.resolveComposeFile(ctx, cfg, out)
	if err != nil {
		return fmt.Errorf("resolving compose file: %w", err)
	}

	// Pre-flight: verify the app image exists when using a pre-built image.
	if err := s.checkAppImage(ctx, cfg, opts, out); err != nil {
		return err
	}

	// Pre-flight: verify the app image was built from this project (ADR-100).
	// Runs after image-existence check so the image is guaranteed to be present.
	if err := s.verifyAppImageIdentity(ctx, cfg, out); err != nil {
		return err
	}

	// Pre-flight: detect and rebuild stale/mismatched app containers.
	if err := s.checkContainerFreshness(ctx, cfg, composeFile, out); err != nil {
		return err
	}

	upOpts := ports.ComposeUpOptions{}
	if opts.Verbose {
		// Stream compose stderr live when --verbose is set so users see
		// build progress in real time.
		upOpts.Stderr = out
	}
	if err := s.compose.Up(ctx, composeFile, nil, upOpts); err != nil {
		// `docker compose up -d` exits non-zero when a
		// service_completed_successfully dependency fails, which is exactly
		// what happens when kratos-migrate cannot authenticate against a
		// kratos-db volume left over from an earlier run with a different
		// password. Diagnose that specific case before the generic error.
		if diagErr := s.kratosCredentialMismatchError(ctx, cfg, composeFile); diagErr != nil {
			return diagErr
		}
		return fmt.Errorf("starting dev environment: %w", err)
	}

	// Post-start: verify the sidecar container is still running.
	if err := s.verifySidecar(ctx, cfg, composeFile, out); err != nil {
		return err
	}

	// Scan for any unhealthy containers and emit a warning above the
	// summary if found. Unhealthy-at-start is a UX warning, not a hard
	// failure — hard failures are caught by the stderr-surfacing path above.
	warning := s.scanUnhealthyContainers(ctx, composeFile)
	if warning != "" {
		fmt.Fprintln(out, warning)
	}

	printStartupSummary(cfg, opts, out)

	if opts.Watch && s.watcher != nil {
		return s.watchLoop(ctx, cfg, opts, composeFile, out)
	}
	return nil
}

// ErrNoCredentialRotator is returned when DevOptions.RotateCredentials is set
// but no ports.CredentialRotator was wired into the DevService. Ignoring the
// flag would leave the old credentials in place while telling the user they
// were replaced.
var ErrNoCredentialRotator = errors.New("--rotate-credentials requires a credential rotator")

// ErrRotateNeedsVolumeRemoval is returned by Run when rotation was requested
// on a project that runs a vibew-managed kratos-db without also removing that
// volume in the same run. Rotating alone replaces the Postgres password while
// the volume keeps the one it was initialised with, so the start that follows
// could only fail in kratos-migrate — the very failure ADR-115 removes from
// the normal path.
var ErrRotateNeedsVolumeRemoval = errors.New("--rotate-credentials cannot start this stack on its own")

// devRotateAndWipeCommand is the single one-command path that rotates
// credentials and drops the volume they no longer match. Shared by the error
// block, the dev help text and the docs wording so they cannot drift.
const devRotateAndWipeCommand = "vibew dev --rebuild --volumes --rotate-credentials"

// CredentialRotationWarning renders the block printed by
// `vibew generate --rotate-credentials`, which rewrites the credential files
// without starting anything. outputDir is the generated-files directory
// holding the .credentials file; when empty the default generated directory is
// used.
//
// `vibew dev` prints DevCredentialRotationNotice instead: it is starting the
// stack in the same breath, so telling the user to wipe the volume "before the
// next start" would contradict the command they just ran.
//
// Every command in the block is runnable as written — no bracketed templates
// and no placeholders. The recovery command and the data-loss wording are
// shared with the kratos-migrate diagnostic (#1436) so the two cannot drift.
func CredentialRotationWarning(outputDir string) string {
	credPath := credentialsFilePath(outputDir)
	return "Rotating credentials: all values in " + credPath + " are being replaced.\n" +
		"\n" +
		"  The kratos-db volume still holds the previous Postgres password, so Kratos\n" +
		"  migration will fail until the volume is removed. Run this before the next\n" +
		"  start (" + kratosDataLossWarning + "):\n" +
		"\n" +
		"    " + kratosRecoveryCommand + "\n" +
		"\n" +
		"  It deletes the rotated .credentials and .env along with the volume, so the\n" +
		"  next 'vibew dev' generates a matching set.\n"
}

// DevCredentialRotationNotice renders the block printed by `vibew dev` when a
// requested rotation can actually produce a working stack. outputDir is the
// generated-files directory; when empty the default generated directory is
// used.
//
// volumesRemoved reports whether this same run already removed the named
// volumes (`--rebuild --volumes`), which is what makes rotation safe on a
// project with a vibew-managed kratos-db. When it is false, rotation was
// allowed because the project runs no such volume at all.
func DevCredentialRotationNotice(outputDir string, volumesRemoved bool) string {
	credPath := credentialsFilePath(outputDir)
	head := "Rotating credentials: all values in " + credPath + " are being replaced.\n\n"
	if volumesRemoved {
		return head +
			"  --volumes removed the kratos-db volume in this run, so the stack starts\n" +
			"  fresh with the new Postgres password.\n"
	}
	return head +
		"  This project runs no vibew-managed kratos-db, so no volume has to be\n" +
		"  removed for the new values to take effect.\n"
}

// devRotationBlockedError renders the refusal for a rotation that cannot work:
// a vibew-managed kratos-db volume that this run does not remove. It names the
// one-command path instead of leaving the user to discover the ordering.
func devRotationBlockedError(outputDir string) error {
	credPath := credentialsFilePath(outputDir)
	return fmt.Errorf("%w\n\n"+
		"  This project runs a vibew-managed kratos-db, and that volume keeps the\n"+
		"  Postgres password it was initialised with. Replacing the password in\n"+
		"  %s alone would leave the two out of step, so this\n"+
		"  start would fail in kratos-migrate with 'password authentication failed\n"+
		"  for user \"kratos\"'.\n"+
		"\n"+
		"Rotate the credentials and remove the volume in one run (%s):\n"+
		"\n"+
		"    %s\n"+
		"\n"+
		"  or: %s && vibew dev",
		ErrRotateNeedsVolumeRemoval, credPath, kratosDataLossWarning,
		devRotateAndWipeCommand, kratosRecoveryCommand)
}

// credentialsFilePath renders the slash-separated path of the .credentials
// file inside outputDir, defaulting to the generated directory when empty.
func credentialsFilePath(outputDir string) string {
	if outputDir == "" {
		outputDir = generatedOutputDir
	}
	return filepath.ToSlash(filepath.Join(outputDir, ".credentials"))
}

// rotateCredentialsOnce performs the single credential rotation requested by
// opts.RotateCredentials and is a no-op when the flag is unset. It is called
// once from Run, before any generation, and never from watchLoop.
//
// On the `--rebuild --volumes` path, Rebuild has already run compose down with
// volume removal and deleted the stale credential files before calling Run, so
// rotation here lands on an empty slate and the stack comes up with the new
// password. Any other rotation request on a project with a vibew-managed
// kratos-db is refused rather than started into a guaranteed
// kratos-migrate failure (ErrRotateNeedsVolumeRemoval).
func (s *DevService) rotateCredentialsOnce(ctx context.Context, cfg *config.Config, opts DevOptions, out io.Writer) error {
	if !opts.RotateCredentials {
		return nil
	}
	if s.credRotator == nil {
		return ErrNoCredentialRotator
	}

	volumesRemoved := opts.Rebuild && opts.RebuildVolumes
	if localKratosMigrateService(cfg) && !volumesRemoved {
		return devRotationBlockedError(generatedOutputDir)
	}

	fmt.Fprintln(out, DevCredentialRotationNotice(generatedOutputDir, volumesRemoved))
	if err := s.credRotator.RotateCredentials(ctx, generatedOutputDir); err != nil {
		return fmt.Errorf("rotating credentials: %w", err)
	}
	return nil
}

// watchLoop watches vibewarden.yaml for changes and, on each debounced event,
// re-generates configuration files and restarts the compose stack.
// It blocks until ctx is cancelled.
func (s *DevService) watchLoop(ctx context.Context, cfg *config.Config, opts DevOptions, composeFile string, out io.Writer) error {
	configPath := opts.ConfigPath
	if configPath == "" {
		configPath = "vibewarden.yaml"
	}

	ch, err := s.watcher.Watch(ctx, configPath)
	if err != nil {
		return fmt.Errorf("starting config watcher: %w", err)
	}

	fmt.Fprintf(out, "Watching %s for changes (press Ctrl+C to stop)...\n", configPath)

	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-ch:
			if !ok {
				// Channel closed — watcher stopped.
				return nil
			}
			slog.Info("config changed, regenerating...")
			fmt.Fprintln(out, "config changed, regenerating...")

			if s.generator != nil {
				if err := s.generator.Generate(ctx, cfg.ToGeneratorInput(), generatedOutputDir); err != nil {
					slog.Error("regeneration failed", "error", err)
					fmt.Fprintf(out, "regeneration failed: %v\n", err)
					continue
				}
			}

			if err := s.compose.Restart(ctx, composeFile, nil); err != nil {
				slog.Error("compose restart failed", "error", err)
				fmt.Fprintf(out, "compose restart failed: %v\n", err)
			}
		}
	}
}

// resolveComposeFile determines the docker-compose.yml path to pass to
// docker compose up:
//
//  1. When a ConfigGenerator is wired, generate files under
//     .vibewarden/generated/ and return the generated compose file path.
//  2. When a hand-crafted docker-compose.yml exists in the working directory,
//     return an empty string so docker compose uses its default discovery.
//  3. Otherwise return an empty string (backward-compatible fallback).
func (s *DevService) resolveComposeFile(ctx context.Context, cfg *config.Config, out io.Writer) (string, error) {
	if s.generator != nil {
		fmt.Fprintln(out, "Generating runtime configuration files...")
		if err := s.generator.Generate(ctx, cfg.ToGeneratorInput(), generatedOutputDir); err != nil {
			return "", fmt.Errorf("generating config: %w", err)
		}
		composePath := filepath.Join(generatedOutputDir, "docker-compose.yml")
		fmt.Fprintf(out, "Generated files written to %s\n", generatedOutputDir)
		return composePath, nil
	}

	// No generator: fall back to an existing docker-compose.yml in the cwd.
	if _, err := os.Stat("docker-compose.yml"); err == nil {
		return "", nil // docker compose will pick it up automatically
	}

	// Nothing available — return empty and let docker compose fail with a
	// clear error message.
	return "", nil
}

// checkAppImage verifies that the app service image exists in the local Docker
// daemon before attempting to start the compose stack.
//
// The check is skipped when:
//   - No imageChecker is wired (s.imageChecker == nil).
//   - cfg.App.Image is empty (no image configured).
//   - cfg.App.Build is set (compose will build the image itself).
//
// When the image is missing, a descriptive error with language-specific build
// instructions is returned so the user knows exactly what to do.
func (s *DevService) checkAppImage(ctx context.Context, cfg *config.Config, opts DevOptions, out io.Writer) error {
	if s.imageChecker == nil {
		return nil
	}
	if cfg.App.Image == "" || cfg.App.Build != "" {
		// Nothing to check: no image configured, or compose builds it.
		return nil
	}

	image := cfg.App.Image
	fmt.Fprintf(out, "Checking app image: %s\n", image)

	exists, err := s.imageChecker.ImageExists(ctx, image)
	if err != nil {
		return fmt.Errorf("checking app image %q: %w", image, err)
	}
	if exists {
		return nil
	}

	return buildMissingImageError(image, opts.DetectedLang)
}

// verifyAppImageIdentity checks that the app image was built from the current
// project root by inspecting its org.vibewarden.project-root-hash label.
//
// The check is skipped (with no error) when:
//   - s.imageInspector is nil (not wired — tests and paths without the check).
//   - cfg.App.Image is empty or cfg.App.Build is set (compose builds the image).
//   - the image is user-managed (app.image differs from the canonical vibew-derived tag).
//   - ProjectRootHash returns an error (filesystem oddity — debug log, skip).
//   - the inspector returns a non-mismatch error (graceful degradation via warn log).
//
// On mismatch or missing label it returns the formatted error from
// formatProjectRootMismatch so the CLI layer can print it and exit 1.
func (s *DevService) verifyAppImageIdentity(ctx context.Context, cfg *config.Config, out io.Writer) error {
	if s.imageInspector == nil {
		return nil
	}
	if cfg.App.Image == "" || cfg.App.Build != "" {
		return nil
	}
	if isUserSetImage(cfg) {
		// User explicitly set app.image to a non-vibew-derived tag — skip the
		// identity check with an informational line.
		fmt.Fprintf(out, "vibew dev: skipping image identity check (app.image is user-managed)\n")
		return nil
	}

	expectedHash, _, err := ProjectRootHash(cfg.ProjectRoot)
	if err != nil {
		// Filesystem oddity: cannot compute the expected hash. Skip rather than
		// invent a false mismatch.
		slog.Debug("project-root hash unavailable; skipping identity check", "error", err)
		return nil
	}

	identity, verifyErr := VerifyAppImageIdentity(ctx, s.imageInspector, cfg.App.Image, expectedHash)
	if errors.Is(verifyErr, ErrProjectRootMismatch) {
		return formatProjectRootMismatch(cfg.App.Image, cfg.ProjectRoot, identity)
	}
	if verifyErr != nil {
		// Inspector failed for a reason other than mismatch (daemon down, etc.).
		// Surface as a warning and continue — same graceful-degradation pattern
		// as checkContainerFreshness.
		slog.Warn("could not verify app image identity; skipping check", "error", verifyErr)
	}
	return nil
}

// isUserSetImage reports whether cfg.App.Image was authored by the user rather
// than derived from cfg.ComposeProjectName(). Returns true when the image
// reference does NOT match the canonical "<project>-app:latest" pattern that
// vibew build would produce. When true, the identity check is skipped because
// the image's labels likely belong to a different toolchain.
func isUserSetImage(cfg *config.Config) bool {
	if cfg.App.Image == "" {
		return false
	}
	canonical := cfg.ComposeProjectName() + "-app:latest"
	return cfg.App.Image != canonical
}

// checkContainerFreshness inspects running app containers for staleness.
// It detects three conditions that indicate a stale container:
//  1. Project name mismatch — the container belongs to a different compose project.
//  2. Image mismatch — the container was built from a different image than configured.
//  3. Age exceeded — the container was created more than MaxContainerAge ago.
//
// When any mismatch is detected, it prints a diagnostic message and calls
// compose.Restart with --force-recreate --build to rebuild the app container.
//
// The check is skipped when:
//   - Neither cfg.App.Image nor cfg.App.Build is set (no app service configured).
//   - PS fails (graceful degradation, same pattern as verifySidecar).
//   - No app container is found in PS output.
func (s *DevService) checkContainerFreshness(ctx context.Context, cfg *config.Config, composeFile string, out io.Writer) error {
	if cfg.App.Image == "" && cfg.App.Build == "" {
		// Nothing to check when no app service is configured.
		return nil
	}

	containers, err := s.compose.PS(ctx, composeFile)
	if err != nil {
		// PS failure is not fatal — skip the freshness check gracefully.
		slog.Warn("could not check container freshness", "error", err)
		return nil
	}

	expectedProject := cfg.ComposeProjectName()
	expectedImage := cfg.App.Image

	for _, c := range containers {
		if c.Service != appServiceName {
			continue
		}

		reason := s.detectStaleness(c, expectedProject, expectedImage)
		if reason == "" {
			return nil
		}

		fmt.Fprintf(out, "Stale app container detected: %s\n", reason)
		fmt.Fprintln(out, "Rebuilding app container (--force-recreate --build)...")

		if err := s.compose.Restart(ctx, composeFile, []string{appServiceName}); err != nil {
			return fmt.Errorf("rebuilding stale app container: %w", err)
		}
		return nil
	}

	// No app container found — nothing to check.
	return nil
}

// detectStaleness returns a non-empty reason string when the container is
// considered stale. Returns an empty string when the container is fresh.
func (s *DevService) detectStaleness(c ports.ContainerInfo, expectedProject, expectedImage string) string {
	// Check project name mismatch.
	if c.Project != "" && expectedProject != "" && c.Project != expectedProject {
		return fmt.Sprintf("project name mismatch (container: %q, expected: %q)", c.Project, expectedProject)
	}

	// Check image mismatch.
	if c.Image != "" && expectedImage != "" && c.Image != expectedImage {
		return fmt.Sprintf("image mismatch (container: %q, expected: %q)", c.Image, expectedImage)
	}

	// Check container age.
	if !c.CreatedAt.IsZero() {
		age := NowFunc().Sub(c.CreatedAt)
		if age > MaxContainerAge {
			return fmt.Sprintf("container age %s exceeds maximum %s", age.Truncate(time.Minute), MaxContainerAge)
		}
	}

	return ""
}

// verifySidecar waits briefly after compose up, then checks whether the
// sidecar container is still running. If it exited or is restarting, the
// last few lines of its logs are printed and an error is returned so that
// the command exits non-zero instead of printing a misleading success message.
//
// The cfg is used only to decide whether the Kratos credential-mismatch
// diagnostic applies; it may describe a project without a kratos-migrate
// service, in which case no extra compose calls are made.
func (s *DevService) verifySidecar(ctx context.Context, cfg *config.Config, composeFile string, out io.Writer) error {
	fmt.Fprintln(out, "Waiting for sidecar to settle...")

	select {
	case <-time.After(SidecarSettleDuration):
	case <-ctx.Done():
		return nil
	}

	containers, err := s.compose.PS(ctx, composeFile)
	if err != nil {
		// PS failure is not fatal — the containers might still be starting.
		slog.Warn("could not check sidecar status", "error", err)
		return nil
	}

	for _, c := range containers {
		if c.Service != sidecarServiceName {
			continue
		}

		state := strings.ToLower(c.State)
		if state == "running" {
			return nil
		}

		// Sidecar is not running — fetch logs for diagnosis.
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Sidecar container is not running (state: "+c.State+").")

		logs, logsErr := s.compose.Logs(ctx, composeFile, sidecarServiceName, 20)
		if logsErr != nil {
			slog.Warn("could not fetch sidecar logs", "error", logsErr)
		} else if logs != "" {
			fmt.Fprintln(out, "")
			fmt.Fprintln(out, "Last sidecar logs:")
			fmt.Fprintln(out, logs)
		}

		// Defensive secondary hook: some compose versions return 0 from `up`
		// even when a completed-successfully dependency failed, so the
		// credential mismatch can also surface here.
		if diagErr := s.kratosCredentialMismatchError(ctx, cfg, composeFile); diagErr != nil {
			return diagErr
		}

		fmt.Fprintln(out, "Sidecar failed to start — run vibew logs or vibew doctor for details.")
		return fmt.Errorf("sidecar failed to start (state: %s)", c.State) //nolint:err113 // dynamic user-facing error
	}

	// Sidecar container not found in PS output — might not be part of the
	// compose project (e.g. user-managed compose file). Not an error.
	return nil
}

// buildMissingImageError constructs a descriptive error for a missing Docker
// image, including language-specific instructions when available.
func buildMissingImageError(image, lang string) error {
	msg := fmt.Sprintf("app image %q not found in the local Docker daemon.\n", image)
	msg += "Build the image first, then run `vibew dev` again.\n\n"

	if instructions, ok := buildInstructionsByLang[lang]; ok {
		msg += fmt.Sprintf("For %s projects:\n  %s\n", lang, instructions)
	} else {
		msg += "Build steps:\n"
		msg += "  1. Build your application binary / artifact.\n"
		msg += "  2. Run `vibew build` to build the Docker image.\n"
		msg += "\n"
		msg += "Tip: set `app.build: \".\"` in vibewarden.yaml to have Compose build the\n"
		msg += "image automatically on every `vibew dev` run (no pre-build required)."
	}

	return fmt.Errorf("%s", msg) //nolint:err113 // dynamic user-facing error message
}

// scanUnhealthyContainers inspects container health across the compose
// project and returns a warning line for the first unhealthy container found.
// Returns an empty string when all containers are healthy (or when PS fails —
// graceful degradation, same pattern as verifySidecar).
func (s *DevService) scanUnhealthyContainers(ctx context.Context, composeFile string) string {
	containers, err := s.compose.PS(ctx, composeFile)
	if err != nil {
		return ""
	}
	for _, c := range containers {
		if strings.EqualFold(c.Health, "unhealthy") {
			return fmt.Sprintf("Warning: service %q unhealthy — run 'vibew logs -f %s'", c.Service, c.Service)
		}
	}
	return ""
}

// summaryURL derives the user-facing URL for the started sidecar:
//   - scheme is "https" when TLS is enabled, "http" otherwise.
//   - host resolves "0.0.0.0", "", and "127.0.0.1" to "localhost".
//   - port falls back to 8443 when unset.
//
// It is a pure function for easy unit testing.
func summaryURL(cfg *config.Config) string {
	scheme := "http"
	if cfg.TLS.Enabled {
		scheme = "https"
	}
	host := cfg.Server.Host
	switch host {
	case "", "0.0.0.0", "127.0.0.1":
		host = "localhost"
	}
	port := cfg.Server.Port
	if port == 0 {
		port = 8443
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

// printStartupSummary writes the post-start hint block.
// Format:
//
//	Started. <url>
//	Logs: vibew logs -f
//	Stop: vibew down
func printStartupSummary(cfg *config.Config, _ DevOptions, out io.Writer) {
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Dev environment started.")
	fmt.Fprintf(out, "Started. %s\n", summaryURL(cfg))
	fmt.Fprintln(out, "Logs: vibew logs -f")
	fmt.Fprintln(out, "Stop: vibew down")
}
