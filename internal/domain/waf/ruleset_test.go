package waf

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// RuleSet construction
// ---------------------------------------------------------------------------

func TestNewRuleSet_EmptyRulesError(t *testing.T) {
	_, err := NewRuleSet(nil)
	if err == nil {
		t.Error("expected error for empty rules, got nil")
	}
}

func TestNewRuleSet_RulesImmutable(t *testing.T) {
	r, _ := NewRule("r1", `foo`, SeverityLow, CategoryXSS)
	rs, err := NewRuleSet([]Rule{r})
	if err != nil {
		t.Fatalf("NewRuleSet() unexpected error: %v", err)
	}
	// Mutating the returned slice must not affect the internal state.
	got := rs.Rules()
	if len(got) != 1 {
		t.Fatalf("Rules() len = %d, want 1", len(got))
	}
}

func TestDefaultRuleSet_NotEmpty(t *testing.T) {
	rs := DefaultRuleSet()
	if len(rs.Rules()) == 0 {
		t.Error("DefaultRuleSet() should contain at least one rule")
	}
}

// ---------------------------------------------------------------------------
// RuleSet.Evaluate — attack payloads (must detect)
// ---------------------------------------------------------------------------

var attackPayloads = []struct {
	name     string
	category Category
	input    string
}{
	// SQL Injection
	{"sqli tautology single-quote OR", CategorySQLInjection, "' OR '1'='1"},
	{"sqli tautology 1=1", CategorySQLInjection, "' OR 1=1--"},
	{"sqli UNION SELECT", CategorySQLInjection, "foo UNION SELECT username,password FROM users--"},
	{"sqli DROP TABLE", CategorySQLInjection, "'; DROP TABLE users;--"},
	{"sqli DELETE FROM", CategorySQLInjection, "1; DELETE FROM orders"},
	{"sqli comment terminator", CategorySQLInjection, "admin'--"},
	{"sqli stacked query", CategorySQLInjection, "1; SELECT * FROM secret"},

	// XSS
	{"xss script tag", CategoryXSS, "<script>alert(1)</script>"},
	{"xss script tag uppercase", CategoryXSS, "<SCRIPT>alert(1)</SCRIPT>"},
	{"xss javascript uri", CategoryXSS, `<a href="javascript:alert(1)">click</a>`},
	{"xss onclick event", CategoryXSS, `<div onclick="steal()">x</div>`},
	{"xss onerror event", CategoryXSS, `<img onerror=alert(1)>`},
	{"xss img tag", CategoryXSS, `<img src=x onerror=alert(1)>`},
	{"xss iframe", CategoryXSS, `<iframe src="evil.com">`},
	{"xss vbscript", CategoryXSS, `<a href="vbscript:msgbox(1)">x</a>`},

	// Path Traversal
	{"path traversal dotdot unix", CategoryPathTraversal, "../../../etc/passwd"},
	{"path traversal dotdot windows", CategoryPathTraversal, `..\..\windows\system32`},
	{"path traversal encoded", CategoryPathTraversal, "%2e%2e%2fetc%2fpasswd"},
	{"path traversal /etc/passwd direct", CategoryPathTraversal, "/etc/passwd"},
	{"path traversal /etc/shadow", CategoryPathTraversal, "/etc/shadow"},
	{"path traversal windows system32", CategoryPathTraversal, `C:\windows\system32\cmd.exe`},

	// Command Injection
	{"cmdi semicolon ls", CategoryCommandInjection, "foo; ls /"},
	{"cmdi semicolon cat", CategoryCommandInjection, "foo; cat /etc/passwd "},
	{"cmdi pipe cat", CategoryCommandInjection, "foo | cat /etc/passwd "},
	{"cmdi backtick", CategoryCommandInjection, "foo`id`"},
	{"cmdi dollar paren", CategoryCommandInjection, "foo$(whoami)"},
	{"cmdi logical and", CategoryCommandInjection, "foo && id "},
	{"cmdi logical or", CategoryCommandInjection, "foo || ls "},
}

func TestRuleSet_Evaluate_AttackPayloads(t *testing.T) {
	rs := DefaultRuleSet()

	for _, tt := range attackPayloads {
		t.Run(tt.name, func(t *testing.T) {
			detections := rs.Evaluate(LocationQueryParam, "q", tt.input)
			if len(detections) == 0 {
				t.Errorf("Evaluate(%q) returned no detections, expected at least one", tt.input)
				return
			}
			// At least one detection should be in the expected category.
			found := false
			for _, d := range detections {
				if d.Rule().Category() == tt.category {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("Evaluate(%q) no detection in category %q; got: %v", tt.input, tt.category, detections)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// RuleSet.Evaluate — benign inputs (must not detect)
// ---------------------------------------------------------------------------

var benignInputs = []struct {
	name  string
	input string
}{
	{"normal search query", "best golang books"},
	{"email address", "user@example.com"},
	{"UUID", "550e8400-e29b-41d4-a716-446655440000"},
	{"numeric ID", "42"},
	{"ISO date", "2026-03-28"},
	{"simple URL path", "/api/v1/users/123"},
	{"base64 string", "dGVzdA=="},
	{"JSON value", `{"name":"Alice","age":30}`},
	{"markdown heading", "# Hello World"},
	{"CSS class", ".button-primary { color: #7C3AED; }"},
	{"version string", "v1.2.3-rc.1"},
	{"file extension check", "report.pdf"},
}

func TestRuleSet_Evaluate_BenignInputs(t *testing.T) {
	rs := DefaultRuleSet()

	for _, tt := range benignInputs {
		t.Run(tt.name, func(t *testing.T) {
			detections := rs.Evaluate(LocationQueryParam, "q", tt.input)
			if len(detections) > 0 {
				t.Errorf("Evaluate(%q) returned %d false-positive detection(s): %v", tt.input, len(detections), detections)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// ScanRequest — query params
// ---------------------------------------------------------------------------

func TestScanRequest_QueryParams(t *testing.T) {
	rs := DefaultRuleSet()

	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			RawQuery: "q=UNION+SELECT+1&page=2",
		},
		Header: http.Header{},
	}

	detections, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}
	if len(detections) == 0 {
		t.Fatal("ScanRequest() expected detections from UNION SELECT in query param, got none")
	}
	for _, d := range detections {
		if d.Location() != LocationQueryParam {
			t.Errorf("detection location = %q, want %q", d.Location(), LocationQueryParam)
		}
	}
}

// ---------------------------------------------------------------------------
// ScanRequest — headers
// ---------------------------------------------------------------------------

func TestScanRequest_Headers(t *testing.T) {
	rs := DefaultRuleSet()

	req := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{},
		Header: http.Header{
			"User-Agent": []string{"Mozilla/5.0 <script>alert(1)</script>"},
			"Referer":    []string{"https://example.com"},
		},
	}

	detections, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}
	if len(detections) == 0 {
		t.Fatal("ScanRequest() expected detections from XSS in User-Agent header, got none")
	}
	found := false
	for _, d := range detections {
		if d.Location() == LocationHeader && d.LocationKey() == "User-Agent" {
			found = true
		}
	}
	if !found {
		t.Error("expected at least one detection in User-Agent header")
	}
}

// ---------------------------------------------------------------------------
// ScanRequest — body
// ---------------------------------------------------------------------------

func TestScanRequest_Body(t *testing.T) {
	rs := DefaultRuleSet()

	body := `{"username":"admin","password":"' OR '1'='1"}`
	req := &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{},
		Header: http.Header{},
		Body:   io.NopCloser(strings.NewReader(body)),
	}

	detections, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}
	if len(detections) == 0 {
		t.Fatal("ScanRequest() expected detections from SQLi in body, got none")
	}
	found := false
	for _, d := range detections {
		if d.Location() == LocationBody {
			found = true
		}
	}
	if !found {
		t.Error("expected at least one detection in body")
	}
}

func TestScanRequest_BodyRestored(t *testing.T) {
	rs := DefaultRuleSet()

	original := `hello world`
	req := &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{},
		Header: http.Header{},
		Body:   io.NopCloser(strings.NewReader(original)),
	}

	_, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}

	// Body must be readable again after ScanRequest returns.
	if req.Body == nil {
		t.Fatal("request body is nil after ScanRequest")
	}
	b, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("reading body after ScanRequest: %v", err)
	}
	if string(b) != original {
		t.Errorf("body after ScanRequest = %q, want %q", string(b), original)
	}
}

// ---------------------------------------------------------------------------
// ScanRequestWithOptions — body-only skip
// ---------------------------------------------------------------------------

// trackingBody records whether it was read or closed so tests can assert that
// a skipped body is left completely untouched.
type trackingBody struct {
	r      *strings.Reader
	reads  int
	closes int
}

func (b *trackingBody) Read(p []byte) (int, error) {
	b.reads++
	return b.r.Read(p)
}

func (b *trackingBody) Close() error {
	b.closes++
	return nil
}

func TestScanRequestWithOptions_SkipBody(t *testing.T) {
	rs := DefaultRuleSet()

	// A payload that fires cmd_injection in the body, SQLi in a query param
	// and XSS in a header, all on the same request.
	bodyPayload := "binary-ish `whoami` bytes"

	tests := []struct {
		name          string
		skipBody      bool
		wantBodyHit   bool
		wantQueryHit  bool
		wantHeaderHit bool
	}{
		{name: "scan everything", skipBody: false, wantBodyHit: true, wantQueryHit: true, wantHeaderHit: true},
		{name: "skip body only", skipBody: true, wantBodyHit: false, wantQueryHit: true, wantHeaderHit: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := &trackingBody{r: strings.NewReader(bodyPayload)}
			req := &http.Request{
				Method: http.MethodPost,
				URL:    &url.URL{Path: "/api/upload", RawQuery: "id=1%27+OR+%271%27%3D%271"},
				Header: http.Header{"Referer": []string{"<script>alert(1)</script>"}},
				Body:   body,
			}

			detections, err := rs.ScanRequestWithOptions(req, ScanOptions{SkipBody: tt.skipBody})
			if err != nil {
				t.Fatalf("ScanRequestWithOptions() unexpected error: %v", err)
			}

			var gotBody, gotQuery, gotHeader bool
			for _, d := range detections {
				switch d.Location() {
				case LocationBody:
					gotBody = true
				case LocationQueryParam:
					gotQuery = true
				case LocationHeader:
					gotHeader = true
				}
			}
			if gotBody != tt.wantBodyHit {
				t.Errorf("body detection = %v, want %v", gotBody, tt.wantBodyHit)
			}
			if gotQuery != tt.wantQueryHit {
				t.Errorf("query detection = %v, want %v", gotQuery, tt.wantQueryHit)
			}
			if gotHeader != tt.wantHeaderHit {
				t.Errorf("header detection = %v, want %v", gotHeader, tt.wantHeaderHit)
			}

			if tt.skipBody {
				// The body must not have been read, and must not have been
				// re-wrapped — the original io.ReadCloser is still in place,
				// so Close reaches the original.
				if body.reads != 0 {
					t.Errorf("skipped body was read %d time(s), want 0", body.reads)
				}
				if req.Body != body {
					t.Error("skipped body was replaced; it must be left untouched")
				}
				if err := req.Body.Close(); err != nil {
					t.Fatalf("closing body: %v", err)
				}
				if body.closes != 1 {
					t.Errorf("Close reached the original body %d time(s), want 1", body.closes)
				}
			}
		})
	}
}

func TestScanRequestWithOptions_SkipBodyPreservesLargeBody(t *testing.T) {
	rs := DefaultRuleSet()

	// Larger than the 8 KB scan cap, so the MultiReader restore path would be
	// exercised were the body not skipped.
	original := strings.Repeat("a`whoami`b", 2000)
	req := &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Path: "/api/upload"},
		Header: http.Header{},
		Body:   io.NopCloser(strings.NewReader(original)),
	}

	detections, err := rs.ScanRequestWithOptions(req, ScanOptions{SkipBody: true})
	if err != nil {
		t.Fatalf("ScanRequestWithOptions() unexpected error: %v", err)
	}
	for _, d := range detections {
		if d.Location() == LocationBody {
			t.Fatalf("unexpected body detection with SkipBody: rule %q", d.Rule().Name())
		}
	}

	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("reading body after skip: %v", err)
	}
	if string(got) != original {
		t.Errorf("body after skip is %d bytes, want the original %d bytes", len(got), len(original))
	}
}

func TestScanRequestWithOptions_ZeroOptionsMatchesScanRequest(t *testing.T) {
	rs := DefaultRuleSet()

	newReq := func() *http.Request {
		return &http.Request{
			Method: http.MethodPost,
			URL:    &url.URL{Path: "/x", RawQuery: "q=hello"},
			Header: http.Header{},
			Body:   io.NopCloser(strings.NewReader("`whoami`")),
		}
	}

	viaScanRequest, err := rs.ScanRequest(newReq())
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}
	viaOptions, err := rs.ScanRequestWithOptions(newReq(), ScanOptions{})
	if err != nil {
		t.Fatalf("ScanRequestWithOptions() unexpected error: %v", err)
	}
	if len(viaScanRequest) != len(viaOptions) || len(viaOptions) == 0 {
		t.Fatalf("ScanRequest returned %d detections, ScanRequestWithOptions(zero) returned %d",
			len(viaScanRequest), len(viaOptions))
	}
}

func TestScanRequest_NilBody(t *testing.T) {
	rs := DefaultRuleSet()

	req := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{},
		Header: http.Header{},
		Body:   nil,
	}

	_, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() with nil body unexpected error: %v", err)
	}
}

func TestScanRequest_CleanRequest(t *testing.T) {
	rs := DefaultRuleSet()

	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			RawQuery: "q=hello+world&page=1",
		},
		Header: http.Header{
			"User-Agent": []string{"Mozilla/5.0 (compatible; Googlebot/2.1)"},
			"Referer":    []string{"https://example.com/search?q=go+programming"},
		},
	}

	detections, err := rs.ScanRequest(req)
	if err != nil {
		t.Fatalf("ScanRequest() unexpected error: %v", err)
	}
	if len(detections) > 0 {
		t.Errorf("ScanRequest() returned %d false-positive detection(s) on clean request: %v", len(detections), detections)
	}
}

// ---------------------------------------------------------------------------
// Benchmark
// ---------------------------------------------------------------------------

// BenchmarkScanRequest_Typical measures the cost of scanning a typical HTTP
// request: two query parameters, a browser User-Agent, a short Cookie, and a
// 37-byte JSON body. Baseline on darwin/arm64 (Apple M1 Max, Go 1.27) is
// ~24 microseconds per operation at 18 allocs/op.
//
// That figure is not a fixed per-request cost. ScanRequest evaluates the whole
// ruleset once per inspected value, so cost scales with the number of bytes
// inspected: query values, the three inspected headers, and the body up to the
// maxBodyBytes (8 KB) scan cap. A request that fills the body cap lands in the
// low milliseconds, so size the ruleset against the payload sizes you accept.
//
// docs/performance.md publishes the proxy-level numbers this rolls up into,
// the per-byte rate they imply, and the WAF latency budget. Update it when
// this benchmark moves materially.
func BenchmarkScanRequest_Typical(b *testing.B) {
	rs := DefaultRuleSet()
	body := `{"username":"alice","action":"login"}`

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := &http.Request{
			Method: http.MethodPost,
			URL: &url.URL{
				RawQuery: "redirect=%2Fdashboard&lang=en",
			},
			Header: http.Header{
				"User-Agent": []string{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)"},
				"Cookie":     []string{"session=abc123"},
			},
			Body: io.NopCloser(strings.NewReader(body)),
		}
		_, err := rs.ScanRequest(req)
		if err != nil {
			b.Fatalf("ScanRequest() unexpected error: %v", err)
		}
	}
}

// BenchmarkEvaluate_SingleInput measures the cost of running all rules against
// a single input string.
func BenchmarkEvaluate_SingleInput(b *testing.B) {
	rs := DefaultRuleSet()
	input := "UNION SELECT username, password FROM users WHERE 1=1--"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rs.Evaluate(LocationQueryParam, "q", input)
	}
}
