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

// TestEncodeDoc_UsesTwoSpaceIndent asserts that the write-back path never
// reformats a 2-space config into yaml.v3's default 4-space indentation.
func TestEncodeDoc_UsesTwoSpaceIndent(t *testing.T) {
	src := "server:\n  host: \"0.0.0.0\"\n  port: 8443\nupstream:\n  port: 3000\n"

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	out, err := encodeDoc(&doc)
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	if string(out) != src {
		t.Errorf("encodeDoc reformatted the document\n--- want ---\n%s\n--- got ---\n%s", src, out)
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

			out, err := encodeDoc(&doc)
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

	out, err := encodeDoc(&doc)
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	want := "a: 1\n\n# Prometheus metrics\nmetrics:\n  enabled: true\n"
	if string(out) != want {
		t.Errorf("appended section layout mismatch\n--- want ---\n%q\n--- got ---\n%q", want, string(out))
	}
}

// TestEncodeDoc_KeepsBlockScalarWhitespace asserts that the blank-line
// whitespace trim never touches a document containing a literal block scalar,
// where a whitespace-only line can be significant content.
func TestEncodeDoc_KeepsBlockScalarWhitespace(t *testing.T) {
	src := "script: |\n  line one\n   \n  line two\n"

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !hasBlockScalar(&doc) {
		t.Fatal("hasBlockScalar should detect the literal scalar")
	}

	out, err := encodeDoc(&doc)
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	if strings.Contains(string(out), "line one\n\nline two") {
		t.Errorf("block scalar content was altered\n--- got ---\n%q", string(out))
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

	out, err := encodeDoc(doc)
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
