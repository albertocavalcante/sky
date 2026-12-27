package lsp

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

var nativeURI = regexp.MustCompile(`^starlark:/native/[a-zA-Z_][a-zA-Z0-9_]*\.bzl$`)

func nativePath(name string) string { return "starlark:/native/" + name + ".bzl" }

// nativeDocuments renders trusted, bundled metadata only. An editor can
// reopen a document after restarting the server, before the next jump.
func nativeDocuments(provider builtins.Provider) map[string]string {
	p, ok := provider.(builtins.NativeProvider)
	if !ok {
		return nil
	}
	origin, functions := p.NativeCatalog()
	docs := make(map[string]string, len(functions))
	for _, fn := range functions {
		uri := nativePath(fn.Name)
		if !nativeURI.MatchString(uri) || origin == "" || fn.Doc == "" {
			continue
		}
		docs[uri] = "# " + signatureText(fn) + "\n#\n# " + strings.ReplaceAll(fn.Doc, "\n", "\n# ") + "\n#\n# Source: " + origin + "\n"
	}
	return docs
}

// Match the Buck2 Starlark LSP reader. Treat the URI strictly as a key.
// https://github.com/meta/buck2/blob/1bcce3f0aa0bb54131e76c282b3aed7026f757ac/starlark-rust/starlark_lsp/src/server.rs#L116-L137
func (s *Server) nativeContents(raw json.RawMessage) (any, error) {
	if len(s.nativeDocuments) == 0 {
		return nil, ErrMethodNotFound
	}
	var params struct {
		URI string `json:"uri"`
	}
	if err := unmarshalParams(raw, &params); err != nil {
		return nil, err
	}
	if !nativeURI.MatchString(params.URI) {
		return nil, &ResponseError{Code: CodeInvalidParams, Message: "expected a native Starlark document URI"}
	}
	var result struct {
		Contents *string `json:"contents"`
	}
	if content, ok := s.nativeDocuments[params.URI]; ok {
		result.Contents = &content
	}
	return result, nil
}

func (s *Server) nativeDefinition(doc *Document, word string, source *build.File) *protocol.Location {
	uri := nativePath(word)
	if _, ok := s.nativeDocuments[uri]; !ok {
		return nil
	}
	p, ok := s.providerFor(doc.URI).(builtins.NativeProvider)
	if !ok {
		return nil
	}
	dialect, kind := s.getDialectAndKind(doc.URI)
	if !p.UsesNativeCatalog(dialect, kind) {
		return nil
	}
	// Even an alias of the exporter can install a shadowing definition.
	// A declaration scan cannot determine the keys of a computed map.
	if exporter := p.DynamicExporter(); source != nil && exporter != "" {
		dynamic := false
		treewalk.Walk(source, func(node build.Expr, _ []build.Expr) {
			if id, ok := node.(*build.Ident); ok && id.Name == exporter {
				dynamic = true
			}
		})
		if dynamic {
			return nil
		}
	}
	return &protocol.Location{Uri: uri}
}
