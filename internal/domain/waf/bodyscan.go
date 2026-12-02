package waf

import (
	"fmt"
	"mime"
	"path"
	"strings"
)

// BodyScanPathRule is the unvalidated, per-path input to NewBodyScanPolicy.
// It describes one path-scoped body-scan exclusion.
type BodyScanPathRule struct {
	// Path is a URL path glob in stdlib path.Match syntax (required).
	// A "*" does not cross a "/": "/api/upload/*" matches "/api/upload/a"
	// but not "/api/upload/a/b".
	Path string

	// MediaTypes restricts the exclusion to these media-type patterns.
	// Empty means "any media type on this path".
	MediaTypes []string
}

// mediaTypePattern is a compiled, lowercased media-type pattern.
// A pattern is either an exact "type/subtype" or a subtype wildcard "type/*".
type mediaTypePattern struct {
	mainType string
	subType  string // "*" matches any subtype
}

// matches reports whether the pattern matches an already-normalised
// (lowercased, parameter-free) media type such as "application/zip".
func (p mediaTypePattern) matches(mediaType string) bool {
	if mediaType == "" {
		return false
	}
	main, sub, ok := splitMediaType(mediaType)
	if !ok {
		return false
	}
	if main != p.mainType {
		return false
	}
	return p.subType == "*" || p.subType == sub
}

// String renders the pattern back to its canonical "type/subtype" form.
func (p mediaTypePattern) String() string { return p.mainType + "/" + p.subType }

// bodyScanPathRule is a compiled per-path body-scan exclusion.
type bodyScanPathRule struct {
	pattern    string
	mediaTypes []mediaTypePattern
}

// BodyScanPolicy is an immutable value object that decides whether the request
// body is exempt from WAF rule evaluation.
//
// The zero value skips nothing: every request body is scanned. That makes
// BodyScanPolicy{} a safe default wherever a policy has not been configured.
type BodyScanPolicy struct {
	skipMediaTypes []mediaTypePattern
	pathRules      []bodyScanPathRule
}

// advisoryMediaTypes lists the text-bearing media types whose exemption is a
// legitimate but noteworthy choice: exempting them removes body scanning from
// traffic that commonly carries injection payloads. Callers log a warning for
// every configured pattern that covers one of these. Any "text/…" pattern is
// advisory too — see isAdvisoryPattern.
var advisoryMediaTypes = []string{
	"application/json",
	"application/x-www-form-urlencoded",
	"multipart/form-data",
}

// isAdvisoryPattern reports whether pat exempts a text-bearing media type.
func isAdvisoryPattern(pat mediaTypePattern) bool {
	if pat.mainType == "text" {
		return true
	}
	for _, advisory := range advisoryMediaTypes {
		if pat.matches(advisory) {
			return true
		}
	}
	return false
}

// normaliseMediaType extracts the lowercased, parameter-free media type from a
// raw Content-Type header value. It returns an empty string when the header is
// absent or unparseable, which never matches a pattern — the fail-closed case.
func normaliseMediaType(contentType string) string {
	if strings.TrimSpace(contentType) == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return strings.ToLower(mediaType)
}

// NewBodyScanPolicy validates and compiles a body-scan exclusion policy.
//
// skipMediaTypes holds media-type patterns ("application/zip", "image/*") whose
// request body is never scanned, on any path. pathRules holds per-path
// exclusions; a rule with no MediaTypes applies to any media type on its path.
//
// It returns an error for an invalid media-type pattern, a wildcard-everything
// pattern ("*" or "*/*"), an empty path, or an invalid path glob. Error strings
// are prefixed with the offending config key so callers can surface them
// verbatim.
func NewBodyScanPolicy(skipMediaTypes []string, pathRules []BodyScanPathRule) (BodyScanPolicy, error) {
	var p BodyScanPolicy

	for i, raw := range skipMediaTypes {
		pat, err := parseMediaTypePattern(raw)
		if err != nil {
			return BodyScanPolicy{}, fmt.Errorf("body_scan.skip_media_types[%d]: %w", i, err)
		}
		p.skipMediaTypes = append(p.skipMediaTypes, pat)
	}

	for i, rule := range pathRules {
		pattern := strings.TrimSpace(rule.Path)
		if pattern == "" {
			return BodyScanPolicy{}, fmt.Errorf("body_scan.skip_paths[%d].path is required", i)
		}
		if _, err := path.Match(pattern, "/"); err != nil {
			return BodyScanPolicy{}, fmt.Errorf("body_scan.skip_paths[%d].path %q is not a valid glob: %w", i, pattern, err)
		}

		compiled := bodyScanPathRule{pattern: pattern}
		for j, raw := range rule.MediaTypes {
			pat, err := parseMediaTypePattern(raw)
			if err != nil {
				return BodyScanPolicy{}, fmt.Errorf("body_scan.skip_paths[%d].media_types[%d]: %w", i, j, err)
			}
			compiled.mediaTypes = append(compiled.mediaTypes, pat)
		}
		p.pathRules = append(p.pathRules, compiled)
	}

	return p, nil
}

// SkipBody reports whether body inspection must be skipped for a request to
// urlPath carrying the given raw Content-Type header value.
//
// The body is skipped when either the request's media type matches one of the
// policy's skip_media_types patterns, or a skip_paths entry's glob matches
// urlPath and that entry's media types are empty or contain the request's
// media type.
//
// SkipBody fails closed: an empty or unparseable Content-Type never matches a
// media-type pattern, so such a request is still scanned unless a path rule
// with no media types matches.
func (p BodyScanPolicy) SkipBody(urlPath, contentType string) bool {
	mediaType := normaliseMediaType(contentType)

	for _, pat := range p.skipMediaTypes {
		if pat.matches(mediaType) {
			return true
		}
	}

	for _, rule := range p.pathRules {
		ok, err := path.Match(rule.pattern, urlPath)
		if err != nil || !ok {
			continue
		}
		if len(rule.mediaTypes) == 0 {
			return true
		}
		for _, pat := range rule.mediaTypes {
			if pat.matches(mediaType) {
				return true
			}
		}
	}

	return false
}

// AdvisoryMediaTypes returns the configured media-type patterns that cover a
// text-bearing media type (application/json, application/x-www-form-urlencoded,
// multipart/form-data, text/*). Callers log these once at startup so an
// operator sees a coverage-reducing choice in the boot log.
//
// The returned slice is nil when no configured pattern is advisory. Each
// pattern appears at most once, in configuration order.
func (p BodyScanPolicy) AdvisoryMediaTypes() []string {
	var out []string
	seen := make(map[string]bool)

	collect := func(pats []mediaTypePattern) {
		for _, pat := range pats {
			if seen[pat.String()] || !isAdvisoryPattern(pat) {
				continue
			}
			seen[pat.String()] = true
			out = append(out, pat.String())
		}
	}

	collect(p.skipMediaTypes)
	for _, rule := range p.pathRules {
		collect(rule.mediaTypes)
	}
	return out
}

// IsZero reports whether the policy skips nothing, i.e. every request body is
// scanned. It lets callers skip per-request work in the common case.
func (p BodyScanPolicy) IsZero() bool {
	return len(p.skipMediaTypes) == 0 && len(p.pathRules) == 0
}

// parseMediaTypePattern validates and lowercases a configured media-type
// pattern. It deliberately does not use mime.ParseMediaType: that function's
// treatment of "*" inside a token is an implementation detail, and patterns
// carry no parameters.
func parseMediaTypePattern(raw string) (mediaTypePattern, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return mediaTypePattern{}, fmt.Errorf("media type pattern must not be empty")
	}
	if s == "*" || s == "*/*" {
		return mediaTypePattern{}, fmt.Errorf(
			"media type pattern %q would disable body scanning entirely; use waf.enabled: false or waf.exempt_paths instead", raw)
	}
	main, sub, ok := splitMediaType(s)
	if !ok {
		return mediaTypePattern{}, fmt.Errorf(
			"media type pattern %q must be of the form \"type/subtype\" or \"type/*\"", raw)
	}
	if main == "*" {
		return mediaTypePattern{}, fmt.Errorf(
			"media type pattern %q must not use a wildcard type; name the type explicitly (e.g. \"application/*\")", raw)
	}
	return mediaTypePattern{mainType: main, subType: sub}, nil
}

// splitMediaType splits "type/subtype" into its two non-empty parts.
// It reports false when the input is not exactly two non-empty parts.
func splitMediaType(s string) (mainType, subType string, ok bool) {
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", "", false
	}
	if parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
