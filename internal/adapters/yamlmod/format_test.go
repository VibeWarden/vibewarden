package yamlmod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// writeTempYAML writes content to a vibewarden.yaml in a fresh temp directory
// and returns its path.
func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vibewarden.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing vibewarden.yaml: %v", err)
	}
	return path
}

// TestEncodeDoc_PreservesSourceIndent asserts that the write-back path keeps
// the indentation the file already used, rather than imposing one width.
// yaml.v3's encoder defaults to 4, which reformats the 2-space configs vibew
// itself emits (#1537); pinning it to 2 instead just moved the damage onto
// every hand-written config that is not 2-space.
func TestEncodeDoc_PreservesSourceIndent(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "two-space config is untouched",
			src:  "server:\n  host: \"0.0.0.0\"\n  port: 8443\nupstream:\n  port: 3000\n",
		},
		{
			name: "four-space config is untouched",
			src:  "server:\n    host: \"0.0.0.0\"\n    port: 8443\nupstream:\n    port: 3000\n",
		},
		{
			name: "three-space config is untouched",
			src:  "server:\n   host: \"0.0.0.0\"\n   port: 8443\n",
		},
		{
			name: "deep nesting keeps the step width",
			src:  "a:\n    b:\n        c: 1\n",
		},
		{
			name: "flat document has nothing to reindent",
			src:  "a: 1\nb: 2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(tt.src), &doc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}

			out, err := encodeDoc(&doc, []byte(tt.src))
			if err != nil {
				t.Fatalf("encodeDoc: %v", err)
			}
			if string(out) != tt.src {
				t.Errorf("encodeDoc reindented the document\n--- want ---\n%q\n--- got ---\n%q", tt.src, string(out))
			}
		})
	}
}

// TestDetectIndent is the unit table for the width that drives encodeDoc.
func TestDetectIndent(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{"empty source falls back to the default", "", 2},
		{"nil-equivalent whitespace falls back", "\n\n", 2},
		{"flat document falls back", "a: 1\nb: 2\n", 2},
		{"two spaces", "a:\n  b: 1\n", 2},
		{"four spaces", "a:\n    b: 1\n", 4},
		{"narrowest nesting step wins", "a:\n    b:\n        c: 1\nd:\n  e: 1\n", 2},
		{"indented comments are ignored", "a:\n      # note\n    b: 1\n", 4},
		{"sequence items are used only without nested keys", "a:\n  - one\n  - two\n", 2},
		{"nested mapping keys outrank sequence items", "a:\n  - one\nb:\n    c: 1\n", 4},
		{"prose in a block scalar is not structure", "a: |\n    Note that this is prose.\nb:\n  c: 1\n", 2},
		{"implausibly wide indent falls back", "a:\n             b: 1\n", 2},
		{"tab indentation falls back", "a:\n\tb: 1\n", 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := detectIndent([]byte(tt.src)); got != tt.want {
				t.Errorf("detectIndent(%q) = %d, want %d", tt.src, got, tt.want)
			}
		})
	}
}

// TestPreserveBlankLines is the regression table for issue #1537, item 1:
// yaml.v3 does not record blank lines, so a decode/encode round-trip used to
// collapse every section of vibewarden.yaml into one dense block.
func TestPreserveBlankLines(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "blank lines between top-level sections survive",
			src:  "a: 1\n\nb: 2\n\nc: 3\n",
			want: "a: 1\n\nb: 2\n\nc: 3\n",
		},
		{
			name: "no blank lines stays dense",
			src:  "a: 1\nb: 2\n",
			want: "a: 1\nb: 2\n",
		},
		{
			name: "blank line before a commented section survives",
			src:  "a: 1\n\n# section b\nb:\n  x: 1\n",
			want: "a: 1\n\n# section b\nb:\n  x: 1\n",
		},
		{
			name: "blank line inside a nested mapping survives",
			src:  "a:\n  x: 1\n\n  y: 2\n",
			want: "a:\n  x: 1\n\n  y: 2\n",
		},
		{
			name: "leading blank line is not duplicated",
			src:  "a: 1\nb: 2\n",
			want: "a: 1\nb: 2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(tt.src), &doc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			preserveBlankLines([]byte(tt.src), doc.Content[0])

			out, err := encodeDoc(&doc, []byte(tt.src))
			if err != nil {
				t.Fatalf("encodeDoc: %v", err)
			}
			if string(out) != tt.want {
				t.Errorf("round-trip mismatch\n--- want ---\n%q\n--- got ---\n%q", tt.want, string(out))
			}
		})
	}
}

// TestPreserveBlankLines_SeparatesAppendedSection asserts that a section
// appended by an edit is separated from the previous one by a blank line, so
// successive `vibew add` runs produce readable output rather than a wall of
// keys.
func TestPreserveBlankLines_SeparatesAppendedSection(t *testing.T) {
	src := "a: 1\n"

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	root := doc.Content[0]
	appendNode(root, headComment(keyNode("metrics"), "# Prometheus metrics"), mappingNode())
	root.Content[len(root.Content)-1].Content = append(
		root.Content[len(root.Content)-1].Content,
		keyNode("enabled"), scalarNode("true", "!!bool"),
	)

	preserveBlankLines([]byte(src), root)

	out, err := encodeDoc(&doc, []byte(src))
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	want := "a: 1\n\n# Prometheus metrics\nmetrics:\n  enabled: true\n"
	if string(out) != want {
		t.Errorf("appended section layout mismatch\n--- want ---\n%q\n--- got ---\n%q", want, string(out))
	}
}

// TestEncodeDoc_KeepsBlockScalarWhitespace asserts that the blank-line
// whitespace trim leaves a block scalar's own content alone, where a
// whitespace-only line is significant.
func TestEncodeDoc_KeepsBlockScalarWhitespace(t *testing.T) {
	src := "script: |\n  line one\n   \n  line two\n"

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	out, err := encodeDoc(&doc, []byte(src))
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	if strings.Contains(string(out), "line one\n\nline two") {
		t.Errorf("block scalar content was altered\n--- got ---\n%q", string(out))
	}
}

// TestBlockScalarLines pins the span the whitespace trim is exempt from.
//
// The first fix for #1537 skipped the trim for any document that contained a
// block scalar anywhere, which left yaml.v3's indented separator lines — pure
// trailing whitespace — in the rest of the user's config. The exemption is
// scoped to the scalar's own content instead.
func TestBlockScalarLines(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []int // 0-based indices expected to be protected
	}{
		{
			name: "literal content is protected",
			src:  "script: |\n  one\n   \n  two\nnext: 1",
			want: []int{1, 2, 3},
		},
		{
			name: "lines outside the span are not",
			src:  "a:\n  script: |\n    one\n   \n  b: 1\nc: 2",
			want: []int{2},
		},
		{
			name: "folded scalar with chomping and indent indicator",
			src:  "note: >-2\n  one\n  two\nafter: 1",
			want: []int{1, 2},
		},
		{
			name: "keep chomping protects trailing blanks",
			src:  "script: |+\n  one\n   \nafter: 1",
			want: []int{1, 2},
		},
		{
			name: "strip chomping releases trailing blanks",
			src:  "script: |-\n  one\n   \nafter: 1",
			want: []int{1},
		},
		{
			name: "sequence item block scalar",
			src:  "steps:\n  - |\n      one\n     \n      two\n  - three",
			want: []int{2, 3, 4},
		},
		{
			name: "trailing blanks after a clipped block are released",
			src:  "script: |\n  one\n   \nafter: 1",
			want: []int{1},
		},
		{
			name: "a value that merely ends in a pipe is not an indicator",
			src:  "cmd: \"a|\"\n   \nafter: 1",
			want: nil,
		},
		{
			name: "document separator is not an indicator",
			src:  "---\n   \na: 1",
			want: nil,
		},
		{
			name: "no block scalar at all",
			src:  "a: 1\n   \nb: 2",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lines := strings.Split(tt.src, "\n")
			got := blockScalarLines(lines)

			want := make([]bool, len(lines))
			for _, i := range tt.want {
				want[i] = true
			}
			for i := range lines {
				if got[i] != want[i] {
					t.Errorf("line %d (%q) protected = %v, want %v\n--- src ---\n%q",
						i, lines[i], got[i], want[i], tt.src)
				}
			}
		})
	}
}

// TestTrimBlankLineWhitespace_ScopedToBlockScalar is the end of the same
// finding at the level encodeDoc uses: a separator line outside the block
// scalar must come out clean even though the document contains one.
func TestTrimBlankLineWhitespace_ScopedToBlockScalar(t *testing.T) {
	src := "a:\n  script: |\n    one\n   \n    two\n   \n  b: 1\n   \nc: 2\n"
	want := "a:\n  script: |\n    one\n   \n    two\n\n  b: 1\n\nc: 2\n"

	if got := string(trimBlankLineWhitespace([]byte(src))); got != want {
		t.Errorf("trimBlankLineWhitespace\n--- want ---\n%q\n--- got ---\n%q", want, got)
	}
}

// TestPreserveBlankLines_NilAndEmptyInputs asserts the helper is a safe no-op
// for the degenerate cases (new file with no source bytes, nil root).
func TestPreserveBlankLines_NilAndEmptyInputs(t *testing.T) {
	preserveBlankLines(nil, nil)
	preserveBlankLines([]byte("a: 1\n"), nil)
	preserveBlankLines(nil, mappingNode())
}

// TestReadDoc_PreservesTrailingCommentBlock asserts that the trailing
// commented-out "Escape hatches" stanza written by `vibew init` — which
// yaml.v3 attaches to the *document* node, not the root mapping — survives a
// write-back. Rebuilding a fresh document around the root mapping drops it.
func TestReadDoc_PreservesTrailingCommentBlock(t *testing.T) {
	src := "a: 1\n\n# Escape hatches\n# overrides:\n#   compose_file: \"\"\n"
	path := writeTempYAML(t, src)

	doc, data, err := readDoc(path)
	if err != nil {
		t.Fatalf("readDoc: %v", err)
	}
	preserveBlankLines(data, doc.Content[0])

	out, err := encodeDoc(doc, data)
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	if !strings.Contains(string(out), "# Escape hatches") {
		t.Errorf("trailing comment block was dropped\n--- got ---\n%s", out)
	}
	if !strings.Contains(string(out), "#   compose_file: \"\"") {
		t.Errorf("trailing comment block was truncated\n--- got ---\n%s", out)
	}
}
