//go:build ignore

// gen_unions post-processes protocol.go (produced by lspls, which needs the
// network; `just generate-protocol` runs both) and inserts required-key (and optional-key tie-breaking) discrimination into every
// Or_* UnmarshalJSON that has two or more struct variants. Idempotent and exactly reproducible.
//
// Usage: go run gen_unions.go  (from internal/protocol)
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

// special holds hand-written discriminators for unions whose variants are not
// plain structs (MarkedString is itself a union alias).
var special = map[string]string{
	// LSPAny contains recursive arrays and objects; decode them in one pass.
	"Or_LSPArray_LSPObject_bool_float64_int32_string_uint32": "\t" + marker + ": decode nested values in one pass.\n" +
		"\tif len(x) > 0 {\n\t\tv, err := decodeLSPAny(x)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n\t\t*t = v\n\t\treturn nil\n\t}\n",
	"Or_ArrMarkedString_MarkedString_MarkupContent": "\t" + marker + ": MarkupContent has kind+value, MarkedStringWithLanguage has language+value.\n" +
		"\tif unionScore(x, \"kind\", \"value\") >= 0 {\n\t\tvar mc MarkupContent\n\t\tif err := json.Unmarshal(x, &mc); err == nil {\n\t\t\tt.Value = mc\n\t\t\treturn nil\n\t\t}\n\t}\n",
	"Or_CreateFile_DeleteFile_RenameFile_TextDocumentEdit": "\t" + marker + ": resource operations are tagged by their kind field.\n" +
		"\tvar probe struct {\n\t\tKind string `json:\"kind\"`\n\t}\n\tif err := json.Unmarshal(x, &probe); err == nil {\n\t\tswitch probe.Kind {\n" +
		"\t\tcase \"create\":\n\t\t\tvar v CreateFile\n\t\t\tif err := json.Unmarshal(x, &v); err != nil {\n\t\t\t\treturn err\n\t\t\t}\n\t\t\tt.Value = v\n\t\t\treturn nil\n" +
		"\t\tcase \"delete\":\n\t\t\tvar v DeleteFile\n\t\t\tif err := json.Unmarshal(x, &v); err != nil {\n\t\t\t\treturn err\n\t\t\t}\n\t\t\tt.Value = v\n\t\t\treturn nil\n" +
		"\t\tcase \"rename\":\n\t\t\tvar v RenameFile\n\t\t\tif err := json.Unmarshal(x, &v); err != nil {\n\t\t\t\treturn err\n\t\t\t}\n\t\t\tt.Value = v\n\t\t\treturn nil\n\t\t}\n\t}\n" +
		"\tif unionScore(x, \"edits\", \"textDocument\") >= 0 {\n\t\tvar v TextDocumentEdit\n\t\tif err := json.Unmarshal(x, &v); err != nil {\n\t\t\treturn err\n\t\t}\n\t\tt.Value = v\n\t\treturn nil\n\t}\n",
}

const marker = "// union-discriminate"

func main() {
	src, err := os.ReadFile("protocol.go")
	if err != nil {
		panic(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "protocol.go", src, 0)
	if err != nil {
		panic(err)
	}
	structs := map[string]*ast.StructType{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, s := range gd.Specs {
			if ts, ok := s.(*ast.TypeSpec); ok {
				if st, ok := ts.Type.(*ast.StructType); ok {
					structs[ts.Name.Name] = st
				}
			}
		}
	}
	aliases := map[string]string{} // alias name -> target Or_ type
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, sp := range gd.Specs {
			if ts, ok := sp.(*ast.TypeSpec); ok && ts.Assign.IsValid() {
				if id, ok := ts.Type.(*ast.Ident); ok && strings.HasPrefix(id.Name, "Or_") {
					aliases[ts.Name.Name] = id.Name
				}
			}
		}
	}
	// nullable reports whether a Go type can hold JSON null without loss:
	// anything but a struct or a basic scalar, resolving named types and
	// aliases. Unknown types count as nullable (lenient).
	named := map[string]ast.Expr{}
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok {
			for _, sp := range gd.Specs {
				if ts, ok := sp.(*ast.TypeSpec); ok {
					named[ts.Name.Name] = ts.Type
				}
			}
		}
	}

	var nullable func(e ast.Expr, depth int) bool
	nullable = func(e ast.Expr, depth int) bool {
		switch e := e.(type) {
		case *ast.StructType:
			return false
		case *ast.ArrayType:
			return e.Len == nil
		case *ast.Ident:
			if obj := types.Universe.Lookup(e.Name); obj != nil {
				if _, ok := obj.Type().Underlying().(*types.Basic); ok {
					return false
				}
			}
			if e.Name == "LSPAny" || e.Name == "Or_LSPArray_LSPObject_bool_float64_int32_string_uint32" {
				return true
			}
			if _, isAlias := aliases[e.Name]; isAlias || strings.HasPrefix(e.Name, "Or_") {
				return false
			}
			if t, ok := named[e.Name]; ok && depth < 8 {
				return nullable(t, depth+1)
			}
		}
		return true
	}
	// keys collects the required and optional JSON keys of a struct,
	// following embedded structs.
	var keys func(name string, seen map[string]bool) (req, opt, nonNull []string)
	keys = func(name string, seen map[string]bool) (req, opt, nonNull []string) {
		st := structs[name]
		if st == nil || seen[name] {
			return nil, nil, nil
		}
		seen[name] = true
		for _, fld := range st.Fields.List {
			tag := ""
			if fld.Tag != nil {
				tag = reflect.StructTag(strings.Trim(fld.Tag.Value, "`")).Get("json")
			}
			if len(fld.Names) == 0 {
				if id, ok := fld.Type.(*ast.Ident); ok && tag == "" {
					r, o, n := keys(id.Name, seen)
					req, opt, nonNull = append(req, r...), append(opt, o...), append(nonNull, n...)
				}
				continue
			}
			parts := strings.Split(tag, ",")
			if parts[0] == "" || parts[0] == "-" {
				continue
			}
			if strings.Contains(tag, "omitempty") || strings.Contains(tag, "omitzero") {
				opt = append(opt, parts[0])
			} else {
				req = append(req, parts[0])
				// A required field of a plain scalar or struct type is not
				// nullable; pointers, slices, maps, any and union types (and
				// named types or aliases of them) are how lspls spells
				// "T | null".
				if !nullable(fld.Type, 0) {
					nonNull = append(nonNull, parts[0])
				}
			}
		}
		sort.Strings(req)
		sort.Strings(opt)
		sort.Strings(nonNull)
		return req, opt, nonNull
	}

	text := string(src)
	// encoding/json never treats a struct as empty, so an absent optional
	// struct or union field tagged omitempty re-marshals as a zero object or
	// null. omitzero omits it when the struct (or union's Value) is zero.
	fre := regexp.MustCompile("(?m)^(\\t\\w+[ \\t]+(\\w+)[ \\t]+)`json:\"(\\w+),omitempty\"`$")
	text = fre.ReplaceAllStringFunc(text, func(line string) string {
		typ := fre.FindStringSubmatch(line)[2]
		if _, isAlias := aliases[typ]; !isAlias && !strings.HasPrefix(typ, "Or_") && structs[typ] == nil {
			return line
		}
		return strings.Replace(line, ",omitempty", ",omitzero", 1)
	})
	// Strip blocks from a previous run so output is a pure function of the
	// lspls-generated code (regeneration is exact and picks up generator fixes).
	text = regexp.MustCompile(`(?s)\t`+marker+`:.*?\n\tvar h0 `).ReplaceAllString(text, "\tvar h0 ")
	re := regexp.MustCompile(`(?m)^func \(t \*(Or_\w+)\) UnmarshalJSON\(x \[\]byte\) error \{\n\tif string\(x\) == "null" \{\n\t\tt\.Value = nil\n\t\treturn nil\n\t\}\n`)
	vre := regexp.MustCompile(`var h\d+ (\w+)\n`)

	// variants lists the declared variant types of every Or_ union.
	variants := map[string][]string{}
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		end := strings.Index(text[m[1]:], "\n}\n") + m[1]
		for _, vm := range vre.FindAllStringSubmatch(text[m[1]:end], -1) {
			variants[text[m[2]:m[3]]] = append(variants[text[m[2]:m[3]]], vm[1])
		}
	}
	// keySets resolves a variant to the key sets of its struct leaves,
	// expanding union aliases. ok is false if any leaf is not a struct.
	var keySets func(v string, depth int) (sets []string, ok bool)
	keySets = func(v string, depth int) ([]string, bool) {
		if depth > 8 {
			return nil, false
		}
		if structs[v] != nil {
			req, opt, nn := keys(v, map[string]bool{})
			return []string{fmt.Sprintf("keySet{%s, %s, %s}", strSlice(req), strSlice(opt), strSlice(nn))}, true
		}
		target, isAlias := aliases[v]
		if !isAlias {
			return nil, false
		}
		var out []string
		for _, w := range variants[target] {
			sub, ok := keySets(w, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, sub...)
		}
		return out, len(out) > 0
	}

	var sb strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[2]:m[3]]
		if snip, ok := special[name]; ok {
			sb.WriteString(text[last:m[1]])
			sb.WriteString(snip)
			last = m[1]
			continue
		}
		type cand struct {
			typ  string
			sets []string
		}
		var cands []cand
		for _, v := range variants[name] {
			if sets, ok := keySets(v, 0); ok {
				cands = append(cands, cand{v, sets})
			}
		}
		if len(cands) < 2 {
			continue
		}
		var b strings.Builder
		b.WriteString("\t" + marker + ": prefer the struct variant whose required keys are present (most specific wins; optional keys break ties).\n")
		// strict: every variant is a struct, so no later fallback can accept
		// input that the key discrimination rejected.
		strict := len(cands) == len(variants[name])
		// A variant whose required keys are all present but one of them is
		// null is excluded from ranking (unionRank). If such a variant would
		// have outranked every valid one, the input is malformed and is
		// rejected rather than decoded as a less specific variant, which would
		// silently drop the null field.
		var allSets []string
		hasNonNull := false
		for _, c := range cands {
			allSets = append(allSets, c.sets...)
			for _, set := range c.sets {
				if !strings.HasSuffix(set, ", nil}") {
					hasNonNull = true
				}
			}
		}
		b.WriteString("\t{\n\t\tm := unionObject(x)\n\t\tbestScore := -1\n\t\tvar best any\n\t\tfailScore := -1\n\t\tvar failErr error\n")
		if hasNonNull {
			b.WriteString("\t\tnullRank := -1\n\t\tvar nullKey, nullVar string\n")
		}
		fmt.Fprintf(&b, "\t\tif k := unionCaseMismatch(m, %s); k != \"\" {\n\t\t\treturn fmt.Errorf(\"unrecognized field casing %%q\", k)\n\t\t}\n", strings.Join(allSets, ", "))
		for _, c := range cands {
			sets := strings.Join(c.sets, ", ")
			if hasNonNull {
				fmt.Fprintf(&b, "\t\tif r, k := unionNull(m, %s); r > nullRank {\n\t\t\tnullRank, nullKey, nullVar = r, k, %q\n\t\t}\n", sets, c.typ)
			}
			fmt.Fprintf(&b, "\t\tif s := unionRank(m, %s); s > bestScore {\n\t\t\tvar v %s\n\t\t\tif err := json.Unmarshal(x, &v); err != nil {\n\t\t\t\tif s > failScore {\n\t\t\t\t\tfailScore, failErr = s, err\n\t\t\t\t}\n\t\t\t} else {\n\t\t\t\tbest, bestScore = v, s\n\t\t\t}\n\t\t}\n", sets, c.typ)
		}
		if hasNonNull {
			b.WriteString("\t\tif failScore > bestScore && (nullRank < 0 || failScore/1024 >= nullRank/1024) {\n\t\t\treturn boundedUnionError(failErr)\n\t\t}\n")
			b.WriteString("\t\tif nullRank >= 0 && (bestScore < 0 || nullRank/1024 > bestScore/1024) {\n\t\t\treturn fmt.Errorf(\"unmarshal %s: %q is null\", nullVar, nullKey)\n\t\t}\n")
		} else {
			b.WriteString("\t\tif failScore > bestScore {\n\t\t\treturn boundedUnionError(failErr)\n\t\t}\n")
		}
		b.WriteString("\t\tif bestScore >= 0 {\n\t\t\tt.Value = best\n\t\t\treturn nil\n\t\t}\n")
		if !strict {
			b.WriteString("\t\tif m != nil {\n\t\t\treturn fmt.Errorf(\"unmarshal failed to match object variant\")\n\t\t}\n")
		}
		b.WriteString("\t}\n")
		if strict {
			// len(x) > 0 always holds. The try-each-variant fallbacks that
			// lspls emitted below must stay in the file, because a later run
			// reads the variant list from them, and the guard keeps them
			// compilable and vet-clean while making them unreachable.
			fmt.Fprintf(&b, "\t// Every variant is a struct: input the keys did not match is rejected.\n\t// The always-true guard keeps the unreachable lspls fallbacks below\n\t// vet-clean; gen_unions.go re-reads the variants from them.\n\tif len(x) > 0 {\n\t\treturn fmt.Errorf(\"unmarshal failed to match one of [%s]\")\n\t}\n", strings.Join(variants[name], " "))
		}
		sb.WriteString(text[last:m[1]])
		sb.WriteString(b.String())
		last = m[1]
	}
	sb.WriteString(text[last:])
	if err := os.WriteFile("protocol.go", []byte(sb.String()), 0o644); err != nil {
		panic(err)
	}
}

func strSlice(ss []string) string {
	if len(ss) == 0 {
		return "nil"
	}
	q := make([]string, len(ss))
	for i, k := range ss {
		q[i] = fmt.Sprintf("%q", k)
	}
	return "[]string{" + strings.Join(q, ", ") + "}"
}
