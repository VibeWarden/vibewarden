package yamlmod

import (
	"bytes"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// yamlIndent is the indentation width used when writing YAML back to disk.
// yaml.v3's default encoder indent is 4, which silently reformats every
// vibew-emitted config (they are written with 2). Pinning it to 2 keeps
// `vibew add <feature>` from rewriting lines it did not touch.
const yamlIndent = 2

// encodeDoc marshals a document node with vibew's canonical indentation.
//
// It must be used instead of yaml.Marshal for every write-back path so that
// node-based upserts stay diff-clean against the original file.
func encodeDoc(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(yamlIndent)
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close() //nolint:errcheck // encode error already reported
		return nil, fmt.Errorf("encoding yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("closing yaml encoder: %w", err)
	}

	out := buf.Bytes()
	// yaml.v3 indents the separator line it emits for a blank line inside a
	// nested mapping, leaving trailing whitespace. Strip it so the file stays
	// clean — but never when the document contains a block scalar, where a
	// whitespace-only line can be significant content.
	if !hasBlockScalar(doc) {
		out = trimBlankLineWhitespace(out)
	}
	return out, nil
}

// hasBlockScalar reports whether node or any of its descendants is a literal
// (|) or folded (>) block scalar.
func hasBlockScalar(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind == yaml.ScalarNode &&
		(node.Style == yaml.LiteralStyle || node.Style == yaml.FoldedStyle) {
		return true
	}
	for _, child := range node.Content {
		if hasBlockScalar(child) {
			return true
		}
	}
	return false
}

// trimBlankLineWhitespace replaces whitespace-only lines in data with empty
// lines, leaving every other line byte-identical.
func trimBlankLineWhitespace(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if line != "" && strings.TrimSpace(line) == "" {
			lines[i] = ""
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// preserveBlankLines re-creates the blank lines of the original source in the
// node tree so they survive the write-back.
//
// yaml.v3's parser does not record blank lines: it attaches comments to nodes
// and drops the empty lines between sections, so a decode/encode round-trip
// collapses a human-formatted config into one dense block. The encoder does,
// however, emit a leading empty line when a node's HeadComment starts with a
// newline. preserveBlankLines walks every mapping key and sequence item, looks
// at the line directly above where that node's block started in src, and
// prefixes its HeadComment with a newline when that line was blank.
//
// Nodes added by the current edit have Line == 0 (they were never parsed).
// Those are left alone except for top-level sections, which get a blank-line
// separator so an appended block does not fuse onto the previous one. The
// first key of the document never gets one — that would open the file with a
// stray empty line.
//
// src must be the exact bytes root was parsed from. Passing nil is a no-op.
func preserveBlankLines(src []byte, root *yaml.Node) {
	if root == nil || len(src) == 0 {
		return
	}
	lines := strings.Split(string(src), "\n")
	walkBlankLines(lines, root, 0)
}

// walkBlankLines applies the blank-line restoration to node and recurses into
// its children. depth is the node's nesting level in the document, with 0 for
// the root mapping.
func walkBlankLines(lines []string, node *yaml.Node, depth int) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			val := node.Content[i+1]
			isFirst := depth == 0 && i == 0
			restoreBlankLine(lines, key, depth == 0, isFirst)
			walkBlankLines(lines, val, depth+1)
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			restoreBlankLine(lines, item, false, false)
			if item.Kind == yaml.MappingNode || item.Kind == yaml.SequenceNode {
				walkBlankLines(lines, item, depth+1)
			}
		}
	}
}

// restoreBlankLine prefixes n's HeadComment with a newline when n was preceded
// by a blank line in lines. topLevel marks a key of the document's root
// mapping: those are also separated when they are new (Line == 0), so that an
// appended section is visually detached from the one above it. isFirst
// suppresses the separator for the very first key in the document.
func restoreBlankLine(lines []string, n *yaml.Node, topLevel, isFirst bool) {
	if n == nil || isFirst || strings.HasPrefix(n.HeadComment, "\n") {
		return
	}

	if n.Line == 0 {
		// Newly appended node: only separate top-level sections.
		if topLevel {
			n.HeadComment = "\n" + n.HeadComment
		}
		return
	}

	// The node's block starts at its own line minus its head comment lines.
	start := n.Line - countCommentLines(n.HeadComment)
	// start is 1-indexed; the preceding line is at slice index start-2.
	idx := start - 2
	if idx < 0 || idx >= len(lines) {
		return
	}
	if strings.TrimSpace(lines[idx]) == "" {
		n.HeadComment = "\n" + n.HeadComment
	}
}

// countCommentLines returns the number of source lines a head comment occupies.
func countCommentLines(comment string) int {
	if comment == "" {
		return 0
	}
	return strings.Count(comment, "\n") + 1
}
