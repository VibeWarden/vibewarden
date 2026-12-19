// Package architecture_test — streaming- and upgrade-safety invariants for
// ResponseWriter wrappers.
//
// TestResponseWriterWrappers_ForwardFlushAndUnwrap enforces that every
// http.ResponseWriter implementation in internal/ either forwards Flush() and
// Unwrap() http.ResponseWriter, or is an explicitly allowlisted buffering
// writer that declares neither Unwrap() nor Hijack().
//
// Hiding the underlying writer buffers streaming responses (text/event-stream,
// chunked LLM output) until the connection closes — the defect fixed in #1526 —
// and also breaks the Hijack() that Caddy's reverse proxy performs to tunnel a
// WebSocket, because http.ResponseController reaches both through the same
// Unwrap chain (ADR-118, #1521).
package architecture_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// requiredWrapperMethods are the methods a transparent ResponseWriter wrapper
// must declare in addition to whatever it overrides for its own purposes.
var requiredWrapperMethods = []string{"Flush", "Unwrap"}

// forbiddenBufferingMethods are the methods a deliberately buffering writer
// must NOT declare. Both of them hand a caller the connection underneath while
// the buffered status line and body are still held in memory, so bytes would be
// committed to a connection on which no response was ever written.
var forbiddenBufferingMethods = []string{"Unwrap", "Hijack"}

// bufferingWriters lists the ResponseWriter implementations that buffer the
// whole response by design and therefore cannot be made transparent. Each entry
// names the handler in front of it that must decline the request classes the
// buffer cannot serve.
//
// Adding to this list is a deliberate act: it means "this writer swallows
// streaming and upgrades, and the handler above it knows". The default for a
// new wrapper is the transparent set, which requires Flush and Unwrap.
var bufferingWriters = map[string]string{
	// RetryHandler.ServeHTTP declines non-idempotent methods and protocol
	// upgrades before constructing this writer (ADR-118).
	"adapters/caddy.retryResponseWriter": "internal/adapters/caddy/retry_handler.go",

	// ResponseValidationMiddleware buffers only the egress routes it is
	// explicitly enabled on, and must read the whole body to validate it
	// against the JSON Schema.
	"middleware.bufferingResponseWriter": "internal/middleware/response_validation.go",
}

func TestResponseWriterWrappers_ForwardFlushAndUnwrap(t *testing.T) {
	root := filepath.Join("..", "..", "internal")

	// writers maps "<dir>.<TypeName>" to the file that declares it.
	writers := map[string]string{}
	// embedderCount counts how many of them embed http.ResponseWriter, so a
	// broken scan cannot pass silently.
	embedderCount := 0
	// methods maps "<dir>.<TypeName>" to the set of method names declared on it.
	methods := map[string]map[string]bool{}

	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		dir := filepath.Dir(path)

		// structs collects every struct type declared in this file so a
		// WriteHeader method found below can be matched back to one.
		structs := map[string]bool{}

		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					structs[ts.Name.Name] = true
					if embedsResponseWriter(st) {
						writers[dir+"."+ts.Name.Name] = path
						embedderCount++
						continue
					}
					if hasResponseWriterField(st) {
						writers[dir+"."+ts.Name.Name] = path
					}
				}
			case *ast.FuncDecl:
				recv := receiverTypeName(d)
				if recv == "" {
					continue
				}
				key := dir + "." + recv
				if methods[key] == nil {
					methods[key] = map[string]bool{}
				}
				methods[key][d.Name.Name] = true
			}
		}

		// A struct that declares WriteHeader(int) is a ResponseWriter
		// implementation even when it holds no writer field at all — the case
		// that let middleware.bufferingResponseWriter escape this check.
		for name := range structs {
			key := dir + "." + name
			if methods[key]["WriteHeader"] {
				writers[key] = path
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}

	if embedderCount == 0 {
		t.Fatal("found no structs embedding http.ResponseWriter: the scan is broken")
	}
	if len(writers) < len(bufferingWriters) {
		t.Fatalf("found %d ResponseWriter implementations, fewer than the %d allowlisted buffering writers: the scan is broken",
			len(writers), len(bufferingWriters))
	}

	var seenBuffering []string

	for key, file := range writers {
		short := shortKey(key)

		if _, buffering := bufferingWriters[short]; buffering {
			seenBuffering = append(seenBuffering, short)
			for _, method := range forbiddenBufferingMethods {
				if methods[key][method] {
					t.Errorf("%s (%s) buffers the whole response but declares %s(); "+
						"that hands the caller the connection underneath while the buffered status line is still in memory, "+
						"so the handler in front must decline the request class instead (see ADR-118)",
						short, file, method)
				}
			}
			continue
		}

		for _, method := range requiredWrapperMethods {
			if !methods[key][method] {
				t.Errorf("%s (%s) wraps http.ResponseWriter but does not declare %s(); "+
					"streaming responses through it would be buffered until the connection closes (#1526) "+
					"and a WebSocket upgrade could not hijack past it (ADR-118). "+
					"If it buffers by design, add it to bufferingWriters and keep Unwrap/Hijack off it",
					short, file, method)
			}
		}
	}

	// Every allowlist entry must still exist, so the list cannot rot into a
	// silent exemption for a type that was renamed or deleted.
	for short := range bufferingWriters {
		if !slices.Contains(seenBuffering, short) {
			t.Errorf("bufferingWriters lists %s but the scan did not find it; "+
				"remove the stale entry or fix the scan", short)
		}
	}
}

// shortKey trims the walk prefix from a "<dir>.<TypeName>" key so the reported
// name is stable regardless of where the test is run from.
func shortKey(key string) string {
	prefix := filepath.Join("..", "..", "internal") + string(filepath.Separator)
	return strings.TrimPrefix(key, prefix)
}

// embedsResponseWriter reports whether the struct has an embedded
// http.ResponseWriter field.
func embedsResponseWriter(st *ast.StructType) bool {
	for _, field := range st.Fields.List {
		if len(field.Names) != 0 {
			continue // named field, not embedded
		}
		if isResponseWriterType(field.Type) {
			return true
		}
	}
	return false
}

// hasResponseWriterField reports whether the struct holds a *named* field of
// type http.ResponseWriter. Checking only embedders missed every writer that
// keeps the underlying one in a named field, which is how two buffering
// writers went unchecked until ADR-118.
func hasResponseWriterField(st *ast.StructType) bool {
	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			continue // embedded, handled by embedsResponseWriter
		}
		if isResponseWriterType(field.Type) {
			return true
		}
	}
	return false
}

// isResponseWriterType reports whether expr denotes http.ResponseWriter.
func isResponseWriterType(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return pkg.Name == "http" && sel.Sel.Name == "ResponseWriter"
}

// receiverTypeName returns the base type name of a method receiver, or "" when
// the declaration is a plain function.
func receiverTypeName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.Ident:
		return t.Name
	}
	return ""
}
