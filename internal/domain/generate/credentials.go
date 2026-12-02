// Package generate contains domain types for the stack generation subsystem.
package generate

// Dotenv key names of the credential fields as they appear in .credentials and
// .env. They are part of the generated-stack contract (the compose template
// interpolates them), so they are named constants rather than inline literals.
const (
	// FieldPostgresPassword is the dotenv key of GeneratedCredentials.PostgresPassword.
	FieldPostgresPassword = "POSTGRES_PASSWORD"
	// FieldKratosCookieSecret is the dotenv key of GeneratedCredentials.KratosCookieSecret.
	FieldKratosCookieSecret = "KRATOS_SECRETS_COOKIE"
	// FieldKratosCipherSecret is the dotenv key of GeneratedCredentials.KratosCipherSecret.
	FieldKratosCipherSecret = "KRATOS_SECRETS_CIPHER"
	// FieldGrafanaAdminPassword is the dotenv key of GeneratedCredentials.GrafanaAdminPassword.
	FieldGrafanaAdminPassword = "GRAFANA_ADMIN_PASSWORD"
	// FieldOpenBaoRootToken is the dotenv key of GeneratedCredentials.OpenBaoProdToken.
	// The deprecated OPENBAO_DEV_ROOT_TOKEN spelling is recognised on read by the
	// store adapter and normalised to this name on write.
	FieldOpenBaoRootToken = "OPENBAO_ROOT_TOKEN"
)

// GeneratedCredentials holds the randomly generated credentials for a single
// `vibewarden generate` run. It is a value object — immutable after construction.
// The domain layer does not know how these are persisted or consumed.
type GeneratedCredentials struct {
	// PostgresPassword is the password for the Kratos Postgres database (32 chars).
	PostgresPassword string

	// KratosCookieSecret is the Kratos session cookie signing secret (32 chars).
	KratosCookieSecret string

	// KratosCipherSecret is the Kratos data encryption secret (32 chars).
	KratosCipherSecret string

	// GrafanaAdminPassword is the Grafana admin password (24 chars).
	GrafanaAdminPassword string

	// OpenBaoProdToken is the initial OpenBao root token written to .credentials at
	// bundle time. In dev mode OpenBao accepts it via BAO_DEV_ROOT_TOKEN_ID. In prod
	// mode this value is a placeholder — seed-secrets.sh replaces it with the real
	// root token produced by `bao operator init` on first boot and writes it back to
	// .credentials as OPENBAO_ROOT_TOKEN.
	//
	// Deprecated field name: previously named OpenBaoDevRootToken, previously stored
	// in .credentials as OPENBAO_DEV_ROOT_TOKEN. The env var was renamed to
	// OPENBAO_ROOT_TOKEN in v0.19 (issue #1345). The old name is still recognised in
	// .credentials files for one minor release (until v0.20) via a deprecation warning
	// emitted by `vibew bundle`.
	OpenBaoProdToken string
}

// credentialField binds a dotenv key name to the GeneratedCredentials field it
// is stored in, so that completeness and merge logic can iterate the value
// object field by field without reflection.
type credentialField struct {
	key string
	get func(*GeneratedCredentials) string
	set func(*GeneratedCredentials, string)
}

// credentialFields returns the required credential fields in .credentials file
// order. It is a function rather than a package-level variable so that no
// mutable global state exists in the domain layer.
func credentialFields() []credentialField {
	return []credentialField{
		{
			key: FieldPostgresPassword,
			get: func(c *GeneratedCredentials) string { return c.PostgresPassword },
			set: func(c *GeneratedCredentials, v string) { c.PostgresPassword = v },
		},
		{
			key: FieldKratosCookieSecret,
			get: func(c *GeneratedCredentials) string { return c.KratosCookieSecret },
			set: func(c *GeneratedCredentials, v string) { c.KratosCookieSecret = v },
		},
		{
			key: FieldKratosCipherSecret,
			get: func(c *GeneratedCredentials) string { return c.KratosCipherSecret },
			set: func(c *GeneratedCredentials, v string) { c.KratosCipherSecret = v },
		},
		{
			key: FieldGrafanaAdminPassword,
			get: func(c *GeneratedCredentials) string { return c.GrafanaAdminPassword },
			set: func(c *GeneratedCredentials, v string) { c.GrafanaAdminPassword = v },
		},
		{
			key: FieldOpenBaoRootToken,
			get: func(c *GeneratedCredentials) string { return c.OpenBaoProdToken },
			set: func(c *GeneratedCredentials, v string) { c.OpenBaoProdToken = v },
		},
	}
}

// RequiredCredentialFields returns the dotenv key names that must be non-empty
// for a generated stack to boot, in .credentials file order. The returned slice
// is freshly allocated, so callers may modify it freely.
func RequiredCredentialFields() []string {
	fields := credentialFields()
	keys := make([]string, 0, len(fields))
	for _, f := range fields {
		keys = append(keys, f.key)
	}
	return keys
}

// MissingFields returns the dotenv key names of the credential fields that are
// empty, in .credentials file order. A nil receiver reports every required
// field as missing, which is the "no .credentials file yet" case.
//
// Completeness is deliberately field-by-field rather than file-level: a
// truncated or hand-edited .credentials parses into a partially zero-filled
// value object with no error, and only the empty fields must be regenerated.
func (c *GeneratedCredentials) MissingFields() []string {
	fields := credentialFields()
	missing := make([]string, 0, len(fields))
	for _, f := range fields {
		if c == nil || f.get(c) == "" {
			missing = append(missing, f.key)
		}
	}
	return missing
}

// IsComplete reports whether every required credential field is populated.
// A nil receiver is never complete.
func (c *GeneratedCredentials) IsComplete() bool {
	return len(c.MissingFields()) == 0
}

// MergeCredentials returns a credential set that keeps every non-empty field of
// existing and fills the empty ones from fresh, together with the dotenv key
// names of the fields that were taken from fresh (in .credentials file order).
//
// Neither input is modified. A nil existing yields a copy of fresh with every
// populated field reported as filled. A nil fresh leaves the empty fields of
// existing empty and reports nothing as filled.
//
// This is the whole credential-reuse decision expressed as a pure function:
// credentials are project state whose lifetime must match the lifetime of the
// state they protect (the kratos-db volume), not the lifetime of a CLI
// invocation (ADR-115, supersedes ADR-009 requirement 2).
func MergeCredentials(existing, fresh *GeneratedCredentials) (*GeneratedCredentials, []string) {
	merged := &GeneratedCredentials{}
	if existing != nil {
		*merged = *existing
	}

	fields := credentialFields()
	filled := make([]string, 0, len(fields))
	if fresh == nil {
		return merged, filled
	}

	for _, f := range fields {
		if f.get(merged) != "" {
			continue
		}
		value := f.get(fresh)
		if value == "" {
			continue
		}
		f.set(merged, value)
		filled = append(filled, f.key)
	}
	return merged, filled
}
