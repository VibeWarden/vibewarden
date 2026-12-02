package generate_test

import (
	"slices"
	"testing"

	"github.com/vibewarden/vibewarden/internal/domain/generate"
)

// completeCreds returns a fully populated credential set for merge/completeness
// tests. Values are deliberately recognisable so that a swapped field shows up
// in the failure message.
func completeCreds() *generate.GeneratedCredentials {
	return &generate.GeneratedCredentials{
		PostgresPassword:     "pg-pass",
		KratosCookieSecret:   "cookie-secret",
		KratosCipherSecret:   "cipher-secret",
		GrafanaAdminPassword: "grafana-pass",
		OpenBaoProdToken:     "bao-token",
	}
}

// freshCreds returns a distinct fully populated credential set standing in for
// the output of the credential generator.
func freshCreds() *generate.GeneratedCredentials {
	return &generate.GeneratedCredentials{
		PostgresPassword:     "fresh-pg",
		KratosCookieSecret:   "fresh-cookie",
		KratosCipherSecret:   "fresh-cipher",
		GrafanaAdminPassword: "fresh-grafana",
		OpenBaoProdToken:     "fresh-bao",
	}
}

func TestGeneratedCredentials_FieldsAccessible(t *testing.T) {
	creds := generate.GeneratedCredentials{
		PostgresPassword:     "pg-pass",
		KratosCookieSecret:   "cookie-secret",
		KratosCipherSecret:   "cipher-secret",
		GrafanaAdminPassword: "grafana-pass",
		OpenBaoProdToken:     "bao-token",
	}

	tests := []struct {
		name string
		got  string
		want string
	}{
		{"PostgresPassword", creds.PostgresPassword, "pg-pass"},
		{"KratosCookieSecret", creds.KratosCookieSecret, "cookie-secret"},
		{"KratosCipherSecret", creds.KratosCipherSecret, "cipher-secret"},
		{"GrafanaAdminPassword", creds.GrafanaAdminPassword, "grafana-pass"},
		{"OpenBaoProdToken", creds.OpenBaoProdToken, "bao-token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("%s = %q, want %q", tt.name, tt.got, tt.want)
			}
		})
	}
}

func TestGeneratedCredentials_ZeroValue(t *testing.T) {
	var creds generate.GeneratedCredentials
	if creds.PostgresPassword != "" {
		t.Error("zero-value GeneratedCredentials should have empty PostgresPassword")
	}
}

func TestRequiredCredentialFields(t *testing.T) {
	want := []string{
		"POSTGRES_PASSWORD",
		"KRATOS_SECRETS_COOKIE",
		"KRATOS_SECRETS_CIPHER",
		"GRAFANA_ADMIN_PASSWORD",
		"OPENBAO_ROOT_TOKEN",
	}
	got := generate.RequiredCredentialFields()
	if !slices.Equal(got, want) {
		t.Errorf("RequiredCredentialFields() = %v, want %v", got, want)
	}

	// The returned slice must be a fresh allocation: mutating it must not
	// change what a later call reports.
	got[0] = "MUTATED"
	if generate.RequiredCredentialFields()[0] != "POSTGRES_PASSWORD" {
		t.Error("RequiredCredentialFields() returned a shared slice; callers can corrupt it")
	}
}

func TestGeneratedCredentials_MissingFields(t *testing.T) {
	partial := completeCreds()
	partial.PostgresPassword = ""
	partial.GrafanaAdminPassword = ""

	tests := []struct {
		name  string
		creds *generate.GeneratedCredentials
		want  []string
	}{
		{
			name:  "nil receiver reports every field",
			creds: nil,
			want:  generate.RequiredCredentialFields(),
		},
		{
			name:  "zero value reports every field",
			creds: &generate.GeneratedCredentials{},
			want:  generate.RequiredCredentialFields(),
		},
		{
			name:  "complete set reports nothing",
			creds: completeCreds(),
			want:  []string{},
		},
		{
			name: "single empty field",
			creds: func() *generate.GeneratedCredentials {
				c := completeCreds()
				c.KratosCipherSecret = ""
				return c
			}(),
			want: []string{"KRATOS_SECRETS_CIPHER"},
		},
		{
			name:  "two empty fields reported in file order",
			creds: partial,
			want:  []string{"POSTGRES_PASSWORD", "GRAFANA_ADMIN_PASSWORD"},
		},
		{
			name: "deprecated-only OpenBao token still counts as populated",
			creds: func() *generate.GeneratedCredentials {
				// The store adapter maps OPENBAO_DEV_ROOT_TOKEN onto this
				// field, so such a file must not look incomplete.
				c := completeCreds()
				c.OpenBaoProdToken = "legacy-dev-root-token"
				return c
			}(),
			want: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.creds.MissingFields()
			if !slices.Equal(got, tt.want) {
				t.Errorf("MissingFields() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGeneratedCredentials_IsComplete(t *testing.T) {
	tests := []struct {
		name  string
		creds *generate.GeneratedCredentials
		want  bool
	}{
		{"nil receiver", nil, false},
		{"zero value", &generate.GeneratedCredentials{}, false},
		{"complete", completeCreds(), true},
		{
			name: "one empty field",
			creds: func() *generate.GeneratedCredentials {
				c := completeCreds()
				c.OpenBaoProdToken = ""
				return c
			}(),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.creds.IsComplete(); got != tt.want {
				t.Errorf("IsComplete() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMergeCredentials(t *testing.T) {
	tests := []struct {
		name       string
		existing   *generate.GeneratedCredentials
		fresh      *generate.GeneratedCredentials
		want       *generate.GeneratedCredentials
		wantFilled []string
	}{
		{
			name:       "complete existing ignores fresh entirely",
			existing:   completeCreds(),
			fresh:      freshCreds(),
			want:       completeCreds(),
			wantFilled: []string{},
		},
		{
			name:       "nil existing takes every fresh value",
			existing:   nil,
			fresh:      freshCreds(),
			want:       freshCreds(),
			wantFilled: generate.RequiredCredentialFields(),
		},
		{
			name: "partial existing fills only the empty fields",
			existing: func() *generate.GeneratedCredentials {
				c := completeCreds()
				c.KratosCookieSecret = ""
				c.OpenBaoProdToken = ""
				return c
			}(),
			fresh: freshCreds(),
			want: &generate.GeneratedCredentials{
				PostgresPassword:     "pg-pass",
				KratosCookieSecret:   "fresh-cookie",
				KratosCipherSecret:   "cipher-secret",
				GrafanaAdminPassword: "grafana-pass",
				OpenBaoProdToken:     "fresh-bao",
			},
			wantFilled: []string{"KRATOS_SECRETS_COOKIE", "OPENBAO_ROOT_TOKEN"},
		},
		{
			name:       "nil fresh leaves empty fields empty",
			existing:   &generate.GeneratedCredentials{PostgresPassword: "pg-pass"},
			fresh:      nil,
			want:       &generate.GeneratedCredentials{PostgresPassword: "pg-pass"},
			wantFilled: []string{},
		},
		{
			name:       "empty fresh field is not treated as a fill",
			existing:   &generate.GeneratedCredentials{PostgresPassword: "pg-pass"},
			fresh:      &generate.GeneratedCredentials{KratosCookieSecret: "fresh-cookie"},
			want:       &generate.GeneratedCredentials{PostgresPassword: "pg-pass", KratosCookieSecret: "fresh-cookie"},
			wantFilled: []string{"KRATOS_SECRETS_COOKIE"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Snapshot the inputs so mutation can be detected.
			var existingBefore, freshBefore generate.GeneratedCredentials
			if tt.existing != nil {
				existingBefore = *tt.existing
			}
			if tt.fresh != nil {
				freshBefore = *tt.fresh
			}

			got, filled := generate.MergeCredentials(tt.existing, tt.fresh)

			if got == nil {
				t.Fatal("MergeCredentials() returned nil credentials")
			}
			if *got != *tt.want {
				t.Errorf("MergeCredentials() = %+v, want %+v", *got, *tt.want)
			}
			if !slices.Equal(filled, tt.wantFilled) {
				t.Errorf("MergeCredentials() filled = %v, want %v", filled, tt.wantFilled)
			}

			if tt.existing != nil && *tt.existing != existingBefore {
				t.Errorf("MergeCredentials() mutated existing: %+v", *tt.existing)
			}
			if tt.fresh != nil && *tt.fresh != freshBefore {
				t.Errorf("MergeCredentials() mutated fresh: %+v", *tt.fresh)
			}
			if tt.existing != nil && got == tt.existing {
				t.Error("MergeCredentials() returned the existing pointer; the result must be a copy")
			}
		})
	}
}

func TestMergeCredentials_BothNil(t *testing.T) {
	got, filled := generate.MergeCredentials(nil, nil)
	if got == nil {
		t.Fatal("MergeCredentials(nil, nil) returned nil credentials")
	}
	if *got != (generate.GeneratedCredentials{}) {
		t.Errorf("MergeCredentials(nil, nil) = %+v, want zero value", *got)
	}
	if len(filled) != 0 {
		t.Errorf("MergeCredentials(nil, nil) filled = %v, want empty", filled)
	}
	if got.IsComplete() {
		t.Error("MergeCredentials(nil, nil) must not report a complete set")
	}
}
