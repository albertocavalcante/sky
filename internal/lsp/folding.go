package lsp

import (
	"context"
	"encoding/json"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// handleFoldingRange returns folding ranges for the document.
func (s *Server) handleFoldingRange(ctx context.Context, params json.RawMessage) (any, error) {
	return s.foldingRange(ctx, params, nil)
}

func (s *Server) foldingRange(ctx context.Context, params json.RawMessage, snap *Document) (any, error) {
	var p protocol.FoldingRangeParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	doc := s.documentFor(p.TextDocument.Uri, snap)
	if doc == nil {
		return []protocol.FoldingRange{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	file, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return []protocol.FoldingRange{}, nil
	}

	var ranges []protocol.FoldingRange
	collectFoldingRanges(file, &ranges)

	return ranges, nil
}

// collectFoldingRanges walks every expression so nested collections and calls
// are included regardless of the statement containing them.
func collectFoldingRanges(file *build.File, ranges *[]protocol.FoldingRange) {
	seen := make(map[[2]uint32]bool)
	add := func(start, end int) {
		if start <= 0 || end <= start {
			return
		}
		key := [2]uint32{uint32(start - 1), uint32(end - 1)}
		if !seen[key] {
			seen[key] = true
			*ranges = append(*ranges, protocol.FoldingRange{StartLine: key[0], EndLine: key[1], Kind: "region"})
		}
	}
	treewalk.Walk(file, func(expr build.Expr, _ []build.Expr) {
		switch node := expr.(type) {
		case *build.IfStmt:
			if len(node.True) > 0 {
				_, end := node.True[len(node.True)-1].Span()
				add(node.If.Line, end.Line)
			}
			if len(node.False) > 0 && node.ElsePos.Pos.Line > 0 {
				isElif := false
				if len(node.False) == 1 {
					if nested, ok := node.False[0].(*build.IfStmt); ok && nested.If == node.ElsePos.Pos {
						isElif = true
					}
				}
				if !isElif {
					_, end := node.False[len(node.False)-1].Span()
					add(node.ElsePos.Pos.Line, end.Line)
				}
			}
		case *build.DefStmt, *build.ForStmt, *build.CallExpr, *build.ListExpr, *build.DictExpr, *build.LoadStmt:
			start, end := expr.Span()
			add(start.Line, end.Line)
		}
	})
}
