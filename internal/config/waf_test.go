package config

import (
	"strings"
	"testing"
)

func TestValidateWAF_BodyScan(t *testing.T) {
	tests := []struct {
		name        string
		bodyScan    WAFBodyScanConfig
		wantErrs    int
		errContains string
	}{
		{
			name:     "empty body_scan is valid",
			bodyScan: WAFBodyScanConfig{},
		},
		{
			name: "recommended binary media types are valid",
			bodyScan: WAFBodyScanConfig{
				SkipMediaTypes: []string{"application/zip", "application/octet-stream"},
			},
		},
		{
			name: "subtype wildcard is valid",
			bodyScan: WAFBodyScanConfig{
				SkipMediaTypes: []string{"image/*"},
			},
		},
		{
			name: "path rule without media types is valid",
			bodyScan: WAFBodyScanConfig{
				SkipPaths: []WAFBodyScanPathConfig{{Path: "/api/upload"}},
			},
		},
		{
			name: "path rule with media types is valid",
			bodyScan: WAFBodyScanConfig{
				SkipPaths: []WAFBodyScanPathConfig{
					{Path: "/api/upload/*", MediaTypes: []string{"multipart/form-data"}},
				},
			},
		},
		{
			name: "invalid media type pattern fails",
			bodyScan: WAFBodyScanConfig{
				SkipMediaTypes: []string{"applicationzip"},
			},
			wantErrs:    1,
			errContains: "waf.body_scan.skip_media_types[0]",
		},
		{
			name: "star slash star fails and points at the right escape hatch",
			bodyScan: WAFBodyScanConfig{
				SkipMediaTypes: []string{"*/*"},
			},
			wantErrs:    1,
			errContains: "waf.enabled: false",
		},
		{
			name: "bare star fails",
			bodyScan: WAFBodyScanConfig{
				SkipMediaTypes: []string{"*"},
			},
			wantErrs:    1,
			errContains: "would disable body scanning entirely",
		},
		{
			name: "empty path fails",
			bodyScan: WAFBodyScanConfig{
				SkipPaths: []WAFBodyScanPathConfig{{Path: ""}},
			},
			wantErrs:    1,
			errContains: "waf.body_scan.skip_paths[0].path is required",
		},
		{
			name: "invalid path glob fails",
			bodyScan: WAFBodyScanConfig{
				SkipPaths: []WAFBodyScanPathConfig{{Path: "/api/["}},
			},
			wantErrs:    1,
			errContains: "is not a valid glob",
		},
		{
			name: "invalid media type inside a path rule fails",
			bodyScan: WAFBodyScanConfig{
				SkipPaths: []WAFBodyScanPathConfig{
					{Path: "/api/upload", MediaTypes: []string{"nope"}},
				},
			},
			wantErrs:    1,
			errContains: "waf.body_scan.skip_paths[0].media_types[0]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Config{WAF: WAFConfig{Enabled: true, Mode: "block", BodyScan: tt.bodyScan}}
			errs := validateWAF(c)
			if len(errs) != tt.wantErrs {
				t.Fatalf("validateWAF() returned %d errors %v, want %d", len(errs), errs, tt.wantErrs)
			}
			if tt.errContains != "" && !strings.Contains(strings.Join(errs, "; "), tt.errContains) {
				t.Errorf("errors %v do not contain %q", errs, tt.errContains)
			}
		})
	}
}

// TestValidate_SurfacesWAFBodyScanError proves validateWAF is wired into
// Config.Validate, so vibew validate / vibew bundle fail rather than silently
// no-op on an invalid pattern.
func TestValidate_SurfacesWAFBodyScanError(t *testing.T) {
	c := &Config{
		WAF: WAFConfig{
			Enabled:  true,
			Mode:     "block",
			BodyScan: WAFBodyScanConfig{SkipMediaTypes: []string{"*/*"}},
		},
	}
	err := c.Validate()
	if err == nil {
		t.Fatal("Validate() returned nil, want an error for an invalid body_scan pattern")
	}
	if !strings.Contains(err.Error(), "waf.body_scan.skip_media_types[0]") {
		t.Errorf("Validate() error = %q, want it to name waf.body_scan.skip_media_types[0]", err.Error())
	}
}
