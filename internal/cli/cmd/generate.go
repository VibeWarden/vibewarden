package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	credentialsadapter "github.com/vibewarden/vibewarden/internal/adapters/credentials"
	templateadapter "github.com/vibewarden/vibewarden/internal/adapters/template"
	generateapp "github.com/vibewarden/vibewarden/internal/app/generate"
	opsapp "github.com/vibewarden/vibewarden/internal/app/ops"
	"github.com/vibewarden/vibewarden/internal/config"
	configtemplates "github.com/vibewarden/vibewarden/internal/config/templates"
)

// NewGenerateCmd creates the "vibew generate" subcommand.
//
// version is the CLI build version (e.g. "0.20.0" for a release, "dev" for a
// source build). It is used to pin the sidecar image in the generated
// docker-compose.yml — release builds pin to the matching image tag; source
// builds fall back to :latest + pull_policy: always (ADR-106).
//
// The command reads vibewarden.yaml and writes the generated runtime
// configuration files under .vibewarden/generated/ without starting any
// services. This is useful for inspecting the generated files before running
// `vibew dev`, or for integrating into a CI pipeline.
func NewGenerateCmd(version string) *cobra.Command {
	var (
		configPath        string
		outputDir         string
		rotateCredentials bool
	)

	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate runtime configuration files from vibewarden.yaml",
		Long: `Generate runtime configuration files from vibewarden.yaml.

The following files are written under the output directory
(default: .vibewarden/generated/):

  kratos/kratos.yml          — Ory Kratos configuration
  kratos/identity.schema.json — Identity schema (preset or custom)
  docker-compose.yml         — Docker Compose stack definition

Re-run this command after editing vibewarden.yaml to refresh generated files.
The generated directory is excluded from version control by default (.gitignore).

Credentials in .credentials are generated once per project and reused on every
later run; only missing or empty values are filled in. Pass --rotate-credentials
to replace them all — the kratos-db volume still holds the previous Postgres
password, so 'vibew down -v --yes' is required before the next start.

Examples:
  vibew generate
  vibew generate --config ./my-vibewarden.yaml
  vibew generate --output-dir /tmp/vw-generated
  vibew generate --rotate-credentials`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// generate only needs vibewarden.yaml — not full scaffolding.
			// Users who wrote vibewarden.yaml manually (without vibew init/wrap)
			// should still be able to generate docker-compose files.
			if err := requireConfig(configPath); err != nil {
				return err
			}

			cfg, err := loadAndResolve(cmd.Context(), configPath)
			if err != nil {
				return err
			}
			applySidecarImageRef(cfg, version)

			renderer := templateadapter.NewRenderer(configtemplates.FS)
			generator := generateapp.NewServiceWithCredentials(
				renderer,
				credentialsadapter.NewGenerator(),
				credentialsadapter.NewStore(),
			).WithConfigSourcePath(configPath)

			dir := outputDir
			if dir == "" {
				dir = ".vibewarden/generated"
			}

			// Rotation is a one-shot pre-step: Generate below reads the rotated
			// file and reuses it, so the flag is never consulted during
			// generation itself (ADR-115).
			if rotateCredentials {
				fmt.Fprintln(cmd.OutOrStdout(), opsapp.CredentialRotationWarning(dir))
				if err := generator.RotateCredentials(cmd.Context(), outputDir); err != nil {
					return fmt.Errorf("rotating credentials: %w", err)
				}
			}

			if err := generator.Generate(cmd.Context(), cfg.ToGeneratorInput(), outputDir); err != nil {
				return fmt.Errorf("generating config files: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Generated runtime configuration files in %s\n", dir)
			fmt.Fprintf(cmd.OutOrStdout(), "  %s/docker-compose.yml\n", dir)
			if cfg.Auth.Active() && cfg.Auth.Mode == config.AuthModeKratos && !cfg.Kratos.External {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s/kratos/kratos.yml\n", dir)
				fmt.Fprintf(cmd.OutOrStdout(), "  %s/kratos/identity.schema.json\n", dir)
			}
			if cfg.Observability.Enabled {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s/observability/ (prometheus, grafana, loki, promtail, otel-collector)\n", dir)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&configPath, "config", "", "path to vibewarden.yaml (default: ./vibewarden.yaml)")
	cmd.Flags().StringVar(&outputDir, "output-dir", "", "directory to write generated files (default: .vibewarden/generated)")
	cmd.Flags().BoolVar(&rotateCredentials, "rotate-credentials", false, "replace all values in .credentials (requires 'vibew down -v --yes' before the next start)")

	if err := cmd.RegisterFlagCompletionFunc("config", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt
	}); err != nil {
		// registration can only fail when called on a non-existent flag; safe to ignore
		fmt.Fprintln(os.Stderr, "warning: flag completion registration failed:", err)
	}

	return cmd
}
