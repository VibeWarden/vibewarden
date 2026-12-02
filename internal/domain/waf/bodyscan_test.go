package waf

import (
	"strings"
	"testing"
)

func TestNewBodyScanPolicy(t *testing.T) {
	tests := []struct {
		name        string
		mediaTypes  []string
		pathRules   []BodyScanPathRule
		wantErr     bool
		errContains string
	}{
		{
			name:       "empty policy is valid",
			mediaTypes: nil,
			pathRules:  nil,
		},
		{
			name:       "exact media types",
			mediaTypes: []string{"application/zip", "application/octet-stream"},
		},
		{
			name:       "subtype wildcard",
			mediaTypes: []string{"image/*"},
		},
		{
			name:       "uppercase pattern is accepted and lowercased",
			mediaTypes: []string{"Application/ZIP"},
		},
		{
			name:        "missing slash",
			mediaTypes:  []string{"applicationzip"},
			wantErr:     true,
			errContains: "body_scan.skip_media_types[0]",
		},
		{
			name:        "empty type",
			mediaTypes:  []string{"/zip"},
			wantErr:     true,
			errContains: `must be of the form "type/subtype"`,
		},
		{
			name:        "empty subtype",
			mediaTypes:  []string{"application/"},
			wantErr:     true,
			errContains: `must be of the form "type/subtype"`,
		},
		{
			name:        "too many slashes",
			mediaTypes:  []string{"application/zip/extra"},
			wantErr:     true,
			errContains: `must be of the form "type/subtype"`,
		},
		{
			name:        "empty pattern",
			mediaTypes:  []string{""},
			wantErr:     true,
			errContains: "must not be empty",
		},
		{
			name:        "bare star is rejected",
			mediaTypes:  []string{"*"},
			wantErr:     true,
			errContains: "would disable body scanning entirely",
		},
		{
			name:        "star slash star is rejected",
			mediaTypes:  []string{"*/*"},
			wantErr:     true,
			errContains: "would disable body scanning entirely",
		},
		{
			name:        "wildcard type is rejected",
			mediaTypes:  []string{"*/zip"},
			wantErr:     true,
			errContains: "must not use a wildcard type",
		},
		{
			name:        "error index points at the offending entry",
			mediaTypes:  []string{"application/zip", "nope"},
			wantErr:     true,
			errContains: "body_scan.skip_media_types[1]",
		},
		{
			name:      "path rule without media types",
			pathRules: []BodyScanPathRule{{Path: "/api/upload"}},
		},
		{
			name:      "path rule with media types",
			pathRules: []BodyScanPathRule{{Path: "/api/*", MediaTypes: []string{"multipart/form-data"}}},
		},
		{
			name:        "empty path is rejected",
			pathRules:   []BodyScanPathRule{{Path: ""}},
			wantErr:     true,
			errContains: "body_scan.skip_paths[0].path is required",
		},
		{
			name:        "whitespace-only path is rejected",
			pathRules:   []BodyScanPathRule{{Path: "   "}},
			wantErr:     true,
			errContains: "body_scan.skip_paths[0].path is required",
		},
		{
			name:        "invalid glob is rejected",
			pathRules:   []BodyScanPathRule{{Path: "/api/["}},
			wantErr:     true,
			errContains: "is not a valid glob",
		},
		{
			name:        "invalid media type inside a path rule",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload", MediaTypes: []string{"application/zip", "*/*"}}},
			wantErr:     true,
			errContains: "body_scan.skip_paths[0].media_types[1]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewBodyScanPolicy(tt.mediaTypes, tt.pathRules)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewBodyScanPolicy() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.errContains)
				}
				if !got.IsZero() {
					t.Error("policy returned alongside an error must be the zero value")
				}
				return
			}
			wantZero := len(tt.mediaTypes) == 0 && len(tt.pathRules) == 0
			if got.IsZero() != wantZero {
				t.Errorf("IsZero() = %v, want %v", got.IsZero(), wantZero)
			}
		})
	}
}

func TestBodyScanPolicy_SkipBody(t *testing.T) {
	tests := []struct {
		name        string
		mediaTypes  []string
		pathRules   []BodyScanPathRule
		urlPath     string
		contentType string
		want        bool
	}{
		{
			name:        "zero policy skips nothing",
			urlPath:     "/api/upload",
			contentType: "application/zip",
			want:        false,
		},
		{
			name:        "exact media type match on any path",
			mediaTypes:  []string{"application/zip"},
			urlPath:     "/anything/at/all",
			contentType: "application/zip",
			want:        true,
		},
		{
			name:        "media type parameters are stripped",
			mediaTypes:  []string{"application/zip"},
			urlPath:     "/u",
			contentType: "application/zip; charset=utf-8",
			want:        true,
		},
		{
			name:        "multipart boundary parameter is stripped",
			mediaTypes:  []string{"multipart/form-data"},
			urlPath:     "/u",
			contentType: "multipart/form-data; boundary=----abc123",
			want:        true,
		},
		{
			name:        "uppercase header matches lowercase pattern",
			mediaTypes:  []string{"application/octet-stream"},
			urlPath:     "/u",
			contentType: "Application/Octet-Stream",
			want:        true,
		},
		{
			name:        "subtype wildcard matches",
			mediaTypes:  []string{"image/*"},
			urlPath:     "/u",
			contentType: "image/png",
			want:        true,
		},
		{
			name:        "subtype wildcard does not cross the type",
			mediaTypes:  []string{"image/*"},
			urlPath:     "/u",
			contentType: "application/png",
			want:        false,
		},
		{
			name:        "non-matching media type is scanned",
			mediaTypes:  []string{"application/zip"},
			urlPath:     "/u",
			contentType: "application/json",
			want:        false,
		},
		{
			name:        "absent Content-Type is scanned",
			mediaTypes:  []string{"application/zip"},
			urlPath:     "/u",
			contentType: "",
			want:        false,
		},
		{
			name:        "unparseable Content-Type is scanned",
			mediaTypes:  []string{"application/zip"},
			urlPath:     "/u",
			contentType: "application/zip; charset",
			want:        false,
		},
		{
			name:        "path rule with no media types matches any media type",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload"}},
			urlPath:     "/api/upload",
			contentType: "application/json",
			want:        true,
		},
		{
			name:      "path rule with no media types and no Content-Type still matches",
			pathRules: []BodyScanPathRule{{Path: "/api/upload"}},
			urlPath:   "/api/upload",
			want:      true,
		},
		{
			name:        "path rule does not match a different path",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload"}},
			urlPath:     "/api/other",
			contentType: "application/json",
			want:        false,
		},
		{
			name:        "path glob matches one segment",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload/*"}},
			urlPath:     "/api/upload/a",
			contentType: "application/json",
			want:        true,
		},
		{
			name:        "path glob does not cross a slash",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload/*"}},
			urlPath:     "/api/upload/a/b",
			contentType: "application/json",
			want:        false,
		},
		{
			name:        "path and media type conjunction matches",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload", MediaTypes: []string{"multipart/form-data"}}},
			urlPath:     "/api/upload",
			contentType: "multipart/form-data; boundary=x",
			want:        true,
		},
		{
			name:        "path matches but media type does not",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload", MediaTypes: []string{"multipart/form-data"}}},
			urlPath:     "/api/upload",
			contentType: "application/json",
			want:        false,
		},
		{
			name:        "media type matches but path does not",
			pathRules:   []BodyScanPathRule{{Path: "/api/upload", MediaTypes: []string{"multipart/form-data"}}},
			urlPath:     "/api/other",
			contentType: "multipart/form-data",
			want:        false,
		},
		{
			name:        "second path rule matches",
			pathRules:   []BodyScanPathRule{{Path: "/a", MediaTypes: []string{"text/plain"}}, {Path: "/b"}},
			urlPath:     "/b",
			contentType: "application/json",
			want:        true,
		},
		{
			name:        "global media type wins even when no path rule matches",
			mediaTypes:  []string{"application/zip"},
			pathRules:   []BodyScanPathRule{{Path: "/api/upload"}},
			urlPath:     "/elsewhere",
			contentType: "application/zip",
			want:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := NewBodyScanPolicy(tt.mediaTypes, tt.pathRules)
			if err != nil {
				t.Fatalf("NewBodyScanPolicy() unexpected error: %v", err)
			}
			if got := p.SkipBody(tt.urlPath, tt.contentType); got != tt.want {
				t.Errorf("SkipBody(%q, %q) = %v, want %v", tt.urlPath, tt.contentType, got, tt.want)
			}
		})
	}
}

func TestBodyScanPolicy_AdvisoryMediaTypes(t *testing.T) {
	tests := []struct {
		name       string
		mediaTypes []string
		pathRules  []BodyScanPathRule
		want       []string
	}{
		{
			name: "zero policy has no advisories",
		},
		{
			name:       "binary media types are not advisory",
			mediaTypes: []string{"application/zip", "application/octet-stream", "image/*"},
		},
		{
			name:       "json is advisory",
			mediaTypes: []string{"application/zip", "application/json"},
			want:       []string{"application/json"},
		},
		{
			name:       "form encodings are advisory",
			mediaTypes: []string{"application/x-www-form-urlencoded", "multipart/form-data"},
			want:       []string{"application/x-www-form-urlencoded", "multipart/form-data"},
		},
		{
			name:       "any text subtype is advisory",
			mediaTypes: []string{"text/html"},
			want:       []string{"text/html"},
		},
		{
			name:       "text wildcard is advisory",
			mediaTypes: []string{"text/*"},
			want:       []string{"text/*"},
		},
		{
			name:       "application wildcard covers json and is advisory",
			mediaTypes: []string{"application/*"},
			want:       []string{"application/*"},
		},
		{
			name:      "path rule media types are included",
			pathRules: []BodyScanPathRule{{Path: "/u", MediaTypes: []string{"multipart/form-data"}}},
			want:      []string{"multipart/form-data"},
		},
		{
			name:      "path rule with no media types produces no advisory",
			pathRules: []BodyScanPathRule{{Path: "/u"}},
		},
		{
			name:       "duplicates are reported once",
			mediaTypes: []string{"application/json"},
			pathRules:  []BodyScanPathRule{{Path: "/u", MediaTypes: []string{"application/json"}}},
			want:       []string{"application/json"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := NewBodyScanPolicy(tt.mediaTypes, tt.pathRules)
			if err != nil {
				t.Fatalf("NewBodyScanPolicy() unexpected error: %v", err)
			}
			got := p.AdvisoryMediaTypes()
			if len(got) != len(tt.want) {
				t.Fatalf("AdvisoryMediaTypes() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("AdvisoryMediaTypes()[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestNormaliseMediaType(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"empty", "", ""},
		{"whitespace only", "   ", ""},
		{"plain", "application/zip", "application/zip"},
		{"uppercase", "APPLICATION/ZIP", "application/zip"},
		{"with charset", "text/plain; charset=utf-8", "text/plain"},
		{"with boundary", "multipart/form-data; boundary=xyz", "multipart/form-data"},
		{"malformed parameter", "application/zip; charset", ""},
		// mime.ParseMediaType accepts a bare token; it never matches a pattern
		// because patterns always have a type and a subtype.
		{"no slash passes through but matches nothing", "application", "application"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normaliseMediaType(tt.input); got != tt.want {
				t.Errorf("normaliseMediaType(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
