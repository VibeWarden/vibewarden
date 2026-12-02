package yamlmod

import (
	"bytes"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// defaultYAMLIndent is the indentation width used when the source file's own
// indentation cannot be determined — a new file, or a document with no nesting
// to measure. yaml.v3's default encoder indent is 4, which silently reformats
// every vibew-emitted config (they are written with 2).
const defaultYAMLIndent = 2

// maxDetectedIndent bounds the indent read out of a source file. A wider value
// is far more likely to be a misread (a continuation line, wrapped prose) than
// a deliberate layout, so the default is used instead.
const maxDetectedIndent = 10

// encodeDoc marshals a document node with the indentation of the source it was
// parsed from.
//
// It must be used instead of yaml.Marshal for every write-back path so that
// node-based upserts stay diff-clean against the original file. src must be the
// exact bytes doc was parsed from; pass nil for a document that was built from
// scratch, which encodes at defaultYAMLIndent.
func encodeDoc(doc *yaml.Node, src []byte) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(detectIndent(src))
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close() //nolint:errcheck // encode error already reported
		return nil, fmt.Errorf("encoding yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("closing yaml encoder: %w", err)
	}

	// yaml.v3 indents the separator line it emits for a blank line inside a
	// nested mapping, leaving trailing whitespace. Strip it so the file stays
	// clean — except inside a block scalar, where a whitespace-only line is
	// significant content.
	return trimBlankLineWhitespace(buf.Bytes()), nil
}

// detectIndent returns the nesting indentation width used by src.
//
// yaml.v3's encoder applies one indent width to the whole document, so writing
// a file back at a width other than its own reformats every nested line —
// exactly the rewrite #1537 is about. The width is read as the narrowest
// indentation of any nested mapping key in src, which is the step from one
// nesting level to the next. Sequence items are only consulted when the
// document has no nested mapping key at all, because hand-written configs
// routinely indent sequence items less than mapping keys.
//
// Returns defaultYAMLIndent when src is empty, has no nesting, or yields an
// implausible width.
func detectIndent(src []byte) int {
	if len(src) == 0 {
		return defaultYAMLIndent
	}

	mapWidth, seqWidth := 0, 0
	for _, line := range strings.Split(string(src), "\n") {
		body := strings.TrimLeft(line, " ")
		if body == "" || len(body) == len(line) {
			continue // blank, or a top-level line with nothing to measure
		}
		if strings.HasPrefix(body, "#") {
			continue // comment layout is the user's, not the encoder's
		}
		width := len(line) - len(body)
		switch {
		case isSequenceItemLine(body):
			if seqWidth == 0 || width < seqWidth {
				seqWidth = width
			}
		case isMappingKeyLine(body):
			if mapWidth == 0 || width < mapWidth {
				mapWidth = width
			}
		}
	}

	width := mapWidth
	if width == 0 {
		width = seqWidth
	}
	if width < 1 || width > maxDetectedIndent {
		return defaultYAMLIndent
	}
	return width
}

// isSequenceItemLine reports whether body — a line with its leading spaces
// already stripped — starts a block sequence item.
func isSequenceItemLine(body string) bool {
	return body == "-" || strings.HasPrefix(body, "- ")
}

// isMappingKeyLine reports whether body — a line with its leading spaces
// already stripped — is a plain block mapping key.
//
// The key must be a single unquoted token so that prose inside a block scalar
// ("Note: see above") is not mistaken for structure.
func isMappingKeyLine(body string) bool {
	key, _, found := strings.Cut(body, ":")
	if !found || key == "" {
		return false
	}
	return !strings.ContainsAny(key, " \t#\"'")
}

// trimBlankLineWhitespace replaces whitespace-only lines in data with empty
// lines, leaving every other line byte-identical.
//
// Lines inside a block scalar are left alone: there, a whitespace-only line is
// content rather than layout. Scoping the exemption to the block scalar's own
// span — rather than skipping the trim for any document that contains one —
// keeps the rest of such a document free of the trailing whitespace yaml.v3
// writes onto nested separator lines.
func trimBlankLineWhitespace(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	protected := blockScalarLines(lines)
	for i, line := range lines {
		if protected[i] {
			continue
		}
		if line != "" && strings.TrimSpace(line) == "" {
			lines[i] = ""
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// blockScalarLines returns a mask marking every line of lines that belongs to
// the content of a literal (|) or folded (>) block scalar.
//
// A block scalar's content runs from the line after its indicator until the
// first following non-blank line indented no deeper than the indicator's own
// line. Trailing blank lines are part of the content only under keep chomping
// (|+ / >+), where YAML preserves them.
func blockScalarLines(lines []string) []bool {
	protected := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		keep, ok := blockScalarIndicator(lines[i])
		if !ok {
			continue
		}
		openIndent := len(lines[i]) - len(strings.TrimLeft(lines[i], " "))

		end, lastContent := i, i
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "" {
				end = j
				continue
			}
			if len(lines[j])-len(strings.TrimLeft(lines[j], " ")) <= openIndent {
				break
			}
			end, lastContent = j, j
		}
		if !keep {
			end = lastContent
		}
		for j := i + 1; j <= end; j++ {
			protected[j] = true
		}
		i = end
	}
	return protected
}

// blockScalarIndicator reports whether line ends with a block scalar indicator
// and, if so, whether that indicator uses keep chomping (a trailing +).
func blockScalarIndicator(line string) (keep, ok bool) {
	s := strings.TrimRight(line, " \t")
	// Drop a trailing line comment; it cannot be part of the indicator.
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimRight(s[:i], " \t")
	}

	// Strip the chomping and explicit-indentation indicators, which YAML
	// allows in either order (|2- and |-2 are both legal).
	for s != "" {
		c := s[len(s)-1]
		if c == '+' {
			keep = true
		} else if c != '-' && (c < '0' || c > '9') {
			break
		}
		s = s[:len(s)-1]
	}

	if s == "" || (s[len(s)-1] != '|' && s[len(s)-1] != '>') {
		return false, false
	}
	s = strings.TrimRight(s[:len(s)-1], " \t")
	// The indicator has to follow a mapping key ("script: |") or a sequence
	// dash ("- |"), otherwise it is an ordinary scalar that happens to end in
	// a pipe.
	return keep, strings.HasSuffix(s, ":") || strings.HasSuffix(s, "-")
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
