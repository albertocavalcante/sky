package checker

import (
	"fmt"
	"slices"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// BazelContracts selects which Bazel-specific static contract checks run.
// The zero value disables them for non-Bazel dialects and file kinds.
type BazelContracts uint8

const (
	// BazelContractsNone disables Bazel contract checks.
	BazelContractsNone BazelContracts = iota
	// BazelContractsBzl enables Bazel .bzl contract checks.
	BazelContractsBzl
	// BazelContractsBUILD enables Bazel BUILD / BUILD.bazel contract checks.
	BazelContractsBUILD
)

// checkBazelContracts runs the Bazel-specific static contract checks enabled by
// c.opts.BazelContracts.
func (c *Checker) checkBazelContracts(f *syntax.File) []Diagnostic {
	switch c.opts.BazelContracts {
	case BazelContractsBUILD:
		return checkDuplicateLabelsInBUILD(f)
	case BazelContractsBzl:
		var diagnostics []Diagnostic
		diagnostics = append(diagnostics, checkAttrExecutableMissingCfg(f)...)
		diagnostics = append(diagnostics, checkAttrInvalidCfg(f)...)
		diagnostics = append(diagnostics, checkRuleAttrContracts(f)...)
		diagnostics = append(diagnostics, checkProviderUnknownFields(f)...)
		diagnostics = append(diagnostics, checkCallbackSignatures(f)...)
		return diagnostics
	default:
		return nil
	}
}

// --- Shared AST & resolver helpers ---

type callKwArg struct {
	key  *syntax.Ident
	val  syntax.Expr
	expr *syntax.BinaryExpr
}

type parsedCall struct {
	pos      []syntax.Expr
	kw       map[string]callKwArg
	kwOrder  []callKwArg
	hasStar  bool
	hasKwarg bool
	starKw   []syntax.Expr
}

func parseCallArgs(call *syntax.CallExpr) parsedCall {
	pc := parsedCall{
		kw: make(map[string]callKwArg),
	}
	for _, arg := range call.Args {
		switch a := arg.(type) {
		case *syntax.BinaryExpr:
			if a.Op == syntax.EQ {
				if id, ok := a.X.(*syntax.Ident); ok {
					kw := callKwArg{key: id, val: a.Y, expr: a}
					pc.kw[id.Name] = kw
					pc.kwOrder = append(pc.kwOrder, kw)
					continue
				}
			}
			pc.pos = append(pc.pos, arg)
		case *syntax.UnaryExpr:
			switch a.Op {
			case syntax.STAR:
				pc.hasStar = true
			case syntax.STARSTAR:
				pc.hasKwarg = true
				pc.starKw = append(pc.starKw, a.X)
			default:
				pc.pos = append(pc.pos, arg)
			}
		default:
			pc.pos = append(pc.pos, arg)
		}
	}
	return pc
}

func identBinding(e syntax.Expr) *resolve.Binding {
	id, ok := unparen(e).(*syntax.Ident)
	if !ok {
		return nil
	}
	b, _ := id.Binding.(*resolve.Binding)
	return b
}

func isPredeclaredIdent(e syntax.Expr, name string) bool {
	id, ok := unparen(e).(*syntax.Ident)
	if !ok || id.Name != name {
		return false
	}
	b, ok := id.Binding.(*resolve.Binding)
	return ok && b.Scope == resolve.Predeclared
}

func isUniversalOrPredeclaredIdent(e syntax.Expr, name string) bool {
	id, ok := unparen(e).(*syntax.Ident)
	if !ok || id.Name != name {
		return false
	}
	b, ok := id.Binding.(*resolve.Binding)
	return ok && (b.Scope == resolve.Universal || b.Scope == resolve.Predeclared)
}

func isBuiltinBool(e syntax.Expr) (val bool, ok bool) {
	id, ok := unparen(e).(*syntax.Ident)
	if !ok {
		return false, false
	}
	b, ok := id.Binding.(*resolve.Binding)
	if !ok || (b.Scope != resolve.Universal && b.Scope != resolve.Predeclared) {
		return false, false
	}
	switch id.Name {
	case "True":
		return true, true
	case "False":
		return false, true
	default:
		return false, false
	}
}

func isBuiltinNone(e syntax.Expr) bool {
	return isUniversalOrPredeclaredIdent(e, "None")
}

func stringLiteralValue(e syntax.Expr) (string, bool) {
	lit, ok := unparen(e).(*syntax.Literal)
	if !ok || lit.Token != syntax.STRING {
		return "", false
	}
	s, ok := lit.Value.(string)
	return s, ok
}

// countBindingStores counts every store to each binding's defining identifier
// (b.First) within root, including definitions, parameters, assignments,
// augmented assignments, loop variables, and loads.
func countBindingStores(root syntax.Node) map[*syntax.Ident]int {
	counts := make(map[*syntax.Ident]int)
	addIdent := func(id *syntax.Ident) {
		if id == nil {
			return
		}
		if b, ok := id.Binding.(*resolve.Binding); ok && b.First != nil {
			counts[b.First]++
		}
	}
	var addTarget func(e syntax.Expr)
	addTarget = func(e syntax.Expr) {
		switch e := unparen(e).(type) {
		case *syntax.Ident:
			addIdent(e)
		case *syntax.TupleExpr:
			for _, x := range e.List {
				addTarget(x)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				addTarget(x)
			}
		}
	}
	addParams := func(params []syntax.Expr) {
		for _, p := range params {
			switch p := p.(type) {
			case *syntax.Ident:
				addIdent(p)
			case *syntax.BinaryExpr:
				if id, ok := p.X.(*syntax.Ident); ok {
					addIdent(id)
				}
			case *syntax.UnaryExpr:
				if id, ok := p.X.(*syntax.Ident); ok {
					addIdent(id)
				}
			}
		}
	}
	syntax.Walk(root, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			addIdent(n.Name)
			addParams(n.Params)
		case *syntax.LambdaExpr:
			addParams(n.Params)
		case *syntax.AssignStmt:
			addTarget(n.LHS)
		case *syntax.ForStmt:
			addTarget(n.Vars)
		case *syntax.ForClause:
			addTarget(n.Vars)
		case *syntax.LoadStmt:
			for _, id := range n.To {
				addIdent(id)
			}
		}
		return true
	})
	return counts
}

// collectMutatedBindings returns bindings whose value is mutated in place via
// subscript assignment (x[k] = v) or mutating container methods (x.update, etc.), or
// can be, because it gets a second name or is an argument of a function of the project.
func collectMutatedBindings(f *syntax.File) map[*syntax.Ident]bool {
	mutated := make(map[*syntax.Ident]bool)
	loaded := loadedBindings(f)
	// An unreferenced helper cannot change a declaration. Count even
	// indirect uses, such as passing the helper to another function.
	referenced := make(map[*syntax.Ident]bool)
	syntax.Walk(f, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok {
			if b := identBinding(id); b != nil && b.Scope == resolve.Global && b.First != nil && b.First != id {
				referenced[b.First] = true
			}
		}
		return true
	})
	markMutated := func(e syntax.Expr) {
		if b := identBinding(e); b != nil && b.First != nil {
			mutated[b.First] = true
		}
	}
	// share marks what a new name for the value of e can change.
	var share func(e syntax.Expr)
	// A loop or *args exposes the elements, not the container. Calls
	// such as enumerate([A]) can forward them under new names.
	shareElements := func(e syntax.Expr) {
		switch unparen(e).(type) {
		case *syntax.ListExpr, *syntax.TupleExpr, *syntax.CallExpr:
			share(e)
		}
	}
	share = func(e syntax.Expr) {
		switch e := unparen(e).(type) {
		case *syntax.Ident:
			markMutated(e)
		case *syntax.CondExpr:
			share(e.True)
			share(e.False)
		case *syntax.BinaryExpr:
			if e.Op == syntax.AND || e.Op == syntax.OR {
				share(e.X)
				share(e.Y)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				share(x)
			}
		case *syntax.TupleExpr:
			for _, x := range e.List {
				share(x)
			}
		case *syntax.DictExpr:
			for _, x := range e.List {
				share(x.(*syntax.DictEntry).Value)
			}
		case *syntax.CallExpr:
			if dot, ok := unparen(e.Fn).(*syntax.DotExpr); ok && len(e.Args) == 0 && (dot.Name.Name == "items" || dot.Name.Name == "values") {
				if dict, ok := unparen(dot.X).(*syntax.DictExpr); ok {
					share(dict)
				}
				return
			}
			id, ok := unparen(e.Fn).(*syntax.Ident)
			if !ok || !isUniversalOrPredeclaredIdent(id, id.Name) {
				return
			}
			switch id.Name {
			case "min", "max":
				// One argument yields an element (a key for min(dict)).
				// Multiple arguments yield one of the arguments themselves.
				args := e.Args
				if n := len(args); n > 0 {
					if kw, ok := args[n-1].(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
						args = args[:n-1] // key=
					}
				}
				if len(args) == 1 {
					shareElements(args[0])
				} else {
					for _, arg := range args {
						share(arg)
					}
				}
			case "enumerate", "zip", "list", "tuple", "reversed", "sorted":
				for _, arg := range e.Args {
					shareElements(arg)
				}
			}
		}
	}
	mutatingMethods := map[string]bool{
		"append":     true,
		"clear":      true,
		"extend":     true,
		"insert":     true,
		"pop":        true,
		"popitem":    true,
		"remove":     true,
		"setdefault": true,
		"update":     true,
	}
	var visit func(syntax.Node) bool
	visit = func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			if idx, ok := unparen(n.LHS).(*syntax.IndexExpr); ok {
				markMutated(idx.X)
			}
			if n.Op == syntax.EQ {
				share(n.RHS)
			}
		case *syntax.DefStmt:
			for _, param := range n.Params {
				if p, ok := param.(*syntax.BinaryExpr); ok {
					share(p.Y) // a default value
				}
			}
			if b := identBinding(n.Name); b != nil && b.Scope == resolve.Global && b.First == n.Name && !referenced[n.Name] {
				// Only the defaults execute when this function is defined.
				for _, param := range n.Params {
					syntax.Walk(param, visit)
				}
				return false
			}
		case *syntax.ReturnStmt:
			if n.Result != nil {
				share(n.Result)
			}
		case *syntax.LambdaExpr:
			share(n.Body) // implicit return
		case *syntax.ForStmt:
			shareElements(n.X)
		case *syntax.ForClause:
			shareElements(n.X)
		case *syntax.CallExpr:
			if dot, ok := unparen(n.Fn).(*syntax.DotExpr); ok && mutatingMethods[dot.Name.Name] {
				markMutated(dot.X)
			}
			if onlyReadsArguments(n, loaded) {
				break
			}
			for _, arg := range n.Args {
				switch a := arg.(type) {
				case *syntax.BinaryExpr:
					if a.Op == syntax.EQ {
						share(a.Y)
						continue
					}
				case *syntax.UnaryExpr:
					if a.Op == syntax.STAR && a.X != nil {
						shareElements(a.X)
					}
					continue // **x is a copy
				}
				share(arg)
			}
		}
		return true
	}
	syntax.Walk(f, visit)
	return mutated
}

// onlyReadsArguments reports whether call calls a function of the language or of Bazel,
// such as rule or attr.label, or a method that reads or copies its arguments, such as
// x.update. A loaded struct can have any function under such a name.
func onlyReadsArguments(call *syntax.CallExpr, loaded map[*syntax.Ident]bool) bool {
	fn := unparen(call.Fn)
	dot, isMethod := fn.(*syntax.DotExpr)
	for d := dot; d != nil; d, _ = fn.(*syntax.DotExpr) {
		fn = unparen(d.X)
	}
	b := identBinding(fn)
	if b != nil && (b.Scope == resolve.Universal || b.Scope == resolve.Predeclared) {
		return true
	}
	if !isMethod || b != nil && loaded[b.First] {
		return false
	}
	switch dot.Name.Name {
	case "update", "extend", "join", "format":
		return true
	}
	return false
}

// isImmutable reports whether e surely has a value that nothing can change: a literal,
// an attribute such as attr.label(), a tuple of them or a name in immutable.
func isImmutable(e syntax.Expr, immutable map[*syntax.Ident]bool) bool {
	switch e := unparen(e).(type) {
	case *syntax.Ident:
		b := identBinding(e)
		return b != nil && immutable[b.First]
	case *syntax.Literal:
		return true
	case *syntax.TupleExpr:
		return !slices.ContainsFunc(e.List, func(x syntax.Expr) bool { return !isImmutable(x, immutable) })
	case *syntax.CallExpr:
		dot, ok := unparen(e.Fn).(*syntax.DotExpr)
		return ok && isPredeclaredIdent(dot.X, "attr")
	}
	return false
}

// collectTopLevelImmutableConsts returns top-level global bindings that are
// assigned exactly once and never mutated in place.
func collectTopLevelImmutableConsts(f *syntax.File, stores map[*syntax.Ident]int, mutated map[*syntax.Ident]bool) map[*syntax.Ident]syntax.Expr {
	consts := make(map[*syntax.Ident]syntax.Expr)
	immutable := make(map[*syntax.Ident]bool)
	for _, stmt := range f.Stmts {
		assign, ok := stmt.(*syntax.AssignStmt)
		if !ok || assign.Op != syntax.EQ {
			continue
		}
		id, ok := unparen(assign.LHS).(*syntax.Ident)
		if !ok {
			continue
		}
		b, ok := id.Binding.(*resolve.Binding)
		if !ok || b.First == nil || b.Scope != resolve.Global {
			continue
		}
		if stores[b.First] != 1 {
			continue
		}
		immutable[b.First] = isImmutable(assign.RHS, immutable)
		if immutable[b.First] || !mutated[b.First] {
			consts[b.First] = assign.RHS
		}
	}
	return consts
}

// collectSingleDefs returns every DefStmt in f whose binding is never
// reassigned, keyed by its defining identifier (b.First).
func collectSingleDefs(f *syntax.File, stores map[*syntax.Ident]int) map[*syntax.Ident]*syntax.DefStmt {
	defs := make(map[*syntax.Ident]*syntax.DefStmt)
	syntax.Walk(f, func(n syntax.Node) bool {
		def, ok := n.(*syntax.DefStmt)
		if !ok {
			return true
		}
		if b, ok := def.Name.Binding.(*resolve.Binding); ok && b.First != nil && stores[b.First] == 1 {
			defs[b.First] = def
		}
		return true
	})
	return defs
}

// --- Rule 1 (B3): attr-executable-missing-cfg ---

// checkAttrExecutableMissingCfg flags predeclared attr.label(..., executable = True)
// calls that omit the mandatory cfg parameter (or pass cfg = None) without **kwargs.
func checkAttrExecutableMissingCfg(f *syntax.File) []Diagnostic {
	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		dot, ok := unparen(call.Fn).(*syntax.DotExpr)
		if !ok || dot.Name.Name != "label" || !isPredeclaredIdent(dot.X, "attr") {
			return true
		}
		pc := parseCallArgs(call)
		if pc.hasKwarg || pc.hasStar {
			return true
		}
		execArg, hasExec := pc.kw["executable"]
		if !hasExec {
			return true
		}
		execVal, ok := isBuiltinBool(execArg.val)
		if !ok || !execVal {
			return true
		}
		cfgArg, hasCfg := pc.kw["cfg"]
		if hasCfg && !isBuiltinNone(cfgArg.val) {
			return true
		}
		start, end := call.Span()
		diagnostics = append(diagnostics, Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "attr-executable-missing-cfg",
			Message:  `attr.label(executable = True) requires an explicit cfg parameter (e.g. cfg = "exec" or cfg = "target")`,
		})
		return true
	})
	return diagnostics
}

// --- attr-invalid-cfg ---

// checkAttrInvalidCfg flags a string that the attribute functions with labels reject
// as cfg. Bazel 7 to 9 still accept the old "host": tools/boundary-probe.sh checks this.
func checkAttrInvalidCfg(f *syntax.File) []Diagnostic {
	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		dot, ok := unparen(call.Fn).(*syntax.DotExpr)
		if !ok || !isPredeclaredIdent(dot.X, "attr") {
			return true
		}
		switch dot.Name.Name {
		case "label", "label_list", "label_keyed_string_dict", "string_keyed_label_dict",
			"label_list_dict": // since Bazel 9
		default:
			return true
		}
		cfg, ok := parseCallArgs(call).kw["cfg"]
		if !ok {
			return true
		}
		value, ok := stringLiteralValue(cfg.val)
		if !ok || value == "target" || value == "exec" || value == "host" {
			return true
		}
		start, end := cfg.val.Span()
		diagnostics = append(diagnostics, Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "attr-invalid-cfg",
			Message:  fmt.Sprintf(`attr.%s: cfg must be "target", "exec" or a transition, not %q`, dot.Name.Name, value),
		})
		return true
	})
	return diagnostics
}

// --- Rule 2 (B11): duplicate-label-in-list ---

var knownBuildLabelListAttrs = map[string]bool{
	"srcs":                   true,
	"hdrs":                   true,
	"textual_hdrs":           true,
	"deps":                   true,
	"data":                   true,
	"exports":                true,
	"tools":                  true,
	"toolchains":             true,
	"runtime_deps":           true,
	"exec_compatible_with":   true,
	"target_compatible_with": true,
	"implementation_deps":    true,
}

var nonRuleBuildBuiltins = map[string]bool{
	"depset":            true,
	"environment_group": true,
	"existing_rule":     true,
	"existing_rules":    true,
	"exports_files":     true,
	"fail":              true,
	"glob":              true,
	"licenses":          true,
	"package":           true,
	"package_group":     true,
	"print":             true,
	"select":            true,
	"subpackages":       true,
}

// loadedBindings returns the bindings that load statements make.
func loadedBindings(f *syntax.File) map[*syntax.Ident]bool {
	loaded := make(map[*syntax.Ident]bool)
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			for _, id := range load.To {
				if b := identBinding(id); b != nil && b.First != nil {
					loaded[b.First] = true
				}
			}
		}
	}
	return loaded
}

// loadedCallee returns the name that call calls if it is loaded, or a field of a loaded
// value such as rules.library.
func loadedCallee(call *syntax.CallExpr, loaded map[*syntax.Ident]bool) (string, bool) {
	fn, suffix := unparen(call.Fn), ""
	for {
		dot, ok := fn.(*syntax.DotExpr)
		if !ok {
			break
		}
		fn, suffix = unparen(dot.X), "."+dot.Name.Name+suffix
	}
	b := identBinding(fn)
	if b == nil || !loaded[b.First] {
		return "", false
	}
	return fn.(*syntax.Ident).Name + suffix, true
}

// normalizePackageLocalLabel normalizes ":foo" to "foo" for package-local
// labels only. Non-local labels (starting with "//" or "@") are kept verbatim.
func normalizePackageLocalLabel(label string) string {
	if len(label) > 1 && label[0] == ':' {
		return label[1:]
	}
	return label
}

// checkDuplicateLabelsInBUILD checks top-level rule calls in BUILD files for
// exact duplicate labels within unconditional literal string lists passed to
// known label_list attributes. Bazel refuses them for a rule. A loaded name can also be
// a macro, which may accept them, so it only gets a warning.
func checkDuplicateLabelsInBUILD(f *syntax.File) []Diagnostic {
	var diagnostics []Diagnostic
	loaded := loadedBindings(f)
	for _, stmt := range f.Stmts {
		exprStmt, ok := stmt.(*syntax.ExprStmt)
		if !ok {
			continue
		}
		call, ok := unparen(exprStmt.X).(*syntax.CallExpr)
		if !ok {
			continue
		}
		if id, ok := unparen(call.Fn).(*syntax.Ident); ok && nonRuleBuildBuiltins[id.Name] {
			continue
		}
		severity, note := SeverityError, ""
		if name, ok := loadedCallee(call, loaded); ok {
			severity, note = SeverityWarning, fmt.Sprintf(", an error in Bazel if %s is a rule", name)
		}
		pc := parseCallArgs(call)
		for _, kw := range pc.kwOrder {
			if !knownBuildLabelListAttrs[kw.key.Name] {
				continue
			}
			list, ok := unparen(kw.val).(*syntax.ListExpr)
			if !ok || len(list.List) < 2 {
				continue
			}
			// Only inspect unconditional lists consisting solely of string literals.
			// Lists containing variables, select(...), +, comprehensions, or calls are skipped.
			rawLabels := make([]string, len(list.List))
			allStrings := true
			for i, elem := range list.List {
				s, ok := stringLiteralValue(elem)
				if !ok {
					allStrings = false
					break
				}
				rawLabels[i] = s
			}
			if !allStrings {
				continue
			}
			seen := make(map[string]string, len(rawLabels))
			for i, raw := range rawLabels {
				norm := normalizePackageLocalLabel(raw)
				if first, dup := seen[norm]; dup {
					start, end := list.List[i].Span()
					msg := fmt.Sprintf("duplicate label %q in %q attribute", raw, kw.key.Name)
					if first != raw {
						msg = fmt.Sprintf("duplicate label %q (same as %q) in %q attribute", raw, first, kw.key.Name)
					}
					diagnostics = append(diagnostics, Diagnostic{
						Pos:      start,
						End:      end,
						Severity: severity,
						Code:     "duplicate-label-in-list",
						Message:  msg + note,
					})
				} else {
					seen[norm] = raw
				}
			}
		}
	}
	return diagnostics
}

// --- Rule 3 (B1, B2, B6, B14): rule-attr-contract ---

type ruleKind uint8

const (
	ruleKindBuild ruleKind = iota + 1
	ruleKindRepository
)

type triState uint8

const (
	triFalse triState = iota
	triTrue
	triUnknown
)

type attrKind uint8

const (
	attrKindUnknown attrKind = iota
	attrKindLabel
	attrKindLabelList
	attrKindLabelKeyedStringDict
	attrKindOutput
	attrKindOutputList
	attrKindNonLabel
)

type attrSpec struct {
	kind            attrKind
	allowSingleFile triState // meaningful for attrKindLabel
	executable      triState // meaningful for attrKindLabel
}

// mergedAttrSpec aggregates one attribute across all rules sharing an _impl.
type mergedAttrSpec struct {
	canBeFile       bool
	canBeExecutable bool
	canBeFiles      bool
	canBeOutput     bool
	allProvenLabel  bool
}

func (a attrSpec) toMerged() mergedAttrSpec {
	switch a.kind {
	case attrKindLabel:
		return mergedAttrSpec{
			canBeFile:       a.allowSingleFile != triFalse,
			canBeExecutable: a.executable != triFalse,
			canBeFiles:      true,
			canBeOutput:     false,
			allProvenLabel:  true,
		}
	case attrKindLabelList, attrKindLabelKeyedStringDict:
		return mergedAttrSpec{
			canBeFile:       false,
			canBeExecutable: false,
			canBeFiles:      true,
			canBeOutput:     false,
			allProvenLabel:  false,
		}
	case attrKindOutput, attrKindOutputList:
		return mergedAttrSpec{
			canBeFile:       false,
			canBeExecutable: false,
			canBeFiles:      false,
			canBeOutput:     true,
			allProvenLabel:  false,
		}
	case attrKindNonLabel:
		return mergedAttrSpec{
			canBeFile:       false,
			canBeExecutable: false,
			canBeFiles:      false,
			canBeOutput:     false,
			allProvenLabel:  false,
		}
	default:
		return mergedAttrSpec{
			canBeFile:       true,
			canBeExecutable: true,
			canBeFiles:      true,
			canBeOutput:     true,
			allProvenLabel:  false,
		}
	}
}

func mergeAttrSpecs(existing, incoming mergedAttrSpec) mergedAttrSpec {
	return mergedAttrSpec{
		canBeFile:       existing.canBeFile || incoming.canBeFile,
		canBeExecutable: existing.canBeExecutable || incoming.canBeExecutable,
		canBeFiles:      existing.canBeFiles || incoming.canBeFiles,
		canBeOutput:     existing.canBeOutput || incoming.canBeOutput,
		allProvenLabel:  existing.allProvenLabel && incoming.allProvenLabel,
	}
}

type ruleSchema struct {
	kind            ruleKind
	attrs           map[string]mergedAttrSpec
	outputsClosed   bool
	outputs         map[string]bool
	hasTest         bool
	hasExecutable   bool
	hasBuildSetting bool
}

// Verified against Bazel 9.4.0 via dir(ctx.attr) and extended with
// compatibility attributes from Bazel 6/7/8.
var ruleBaseImplicitAttrs = map[string]bool{
	"_action_listener":               true,
	"_allowlist_function_transition": true,
	"_config_dependencies":           true,
	"applicable_licenses":            true,
	"aspect_hints":                   true,
	"compatible_with":                true,
	"deprecation":                    true,
	"distribs":                       true,
	"exec_compatible_with":           true,
	"exec_properties":                true,
	"expect_failure":                 true,
	"features":                       true,
	"generator_function":             true,
	"generator_location":             true,
	"generator_name":                 true,
	"licenses":                       true,
	"name":                           true,
	"output_licenses":                true,
	"package_metadata":               true,
	"restricted_to":                  true,
	"tags":                           true,
	"target_compatible_with":         true,
	"testonly":                       true,
	"toolchains":                     true,
	"transitive_configs":             true,
	"visibility":                     true,
}

var ruleExecutableImplicitAttrs = map[string]bool{
	"_is_executable":  true,
	"args":            true,
	"output_licenses": true,
}

var ruleTestImplicitAttrs = map[string]bool{
	"_collect_coverage_script":   true,
	"_coverage_report_generator": true,
	"_coverage_support":          true,
	"_is_executable":             true,
	"_run_under_exec_config":     true,
	"_run_under_target_config":   true,
	"_test_runtime":              true,
	"_test_setup_script":         true,
	"_test_wrapper":              true,
	"_xml_generator_script":      true,
	"_xml_writer":                true,
	"args":                       true,
	"env":                        true,
	"env_inherit":                true,
	"flaky":                      true,
	"local":                      true,
	"shard_count":                true,
	"size":                       true,
	"timeout":                    true,
}

var ruleBuildSettingImplicitAttrs = map[string]bool{
	"build_setting_default": true,
	"help":                  true,
}

// Verified against Bazel 9.4.0 via dir(ctx.files).
var ruleImplicitFilesAttrs = map[string]bool{
	"_action_listener":       true,
	"_config_dependencies":   true,
	"applicable_licenses":    true,
	"aspect_hints":           true,
	"compatible_with":        true,
	"exec_compatible_with":   true,
	"package_metadata":       true,
	"restricted_to":          true,
	"target_compatible_with": true,
	"toolchains":             true,
}

var repoRuleImplicitAttrs = map[string]bool{
	"name":         true,
	"repo_mapping": true,
}

func (s *ruleSchema) isImplicitAttr(name string) bool {
	if s.kind == ruleKindRepository {
		return repoRuleImplicitAttrs[name]
	}
	if ruleBaseImplicitAttrs[name] {
		return true
	}
	if s.hasExecutable && ruleExecutableImplicitAttrs[name] {
		return true
	}
	if s.hasTest && ruleTestImplicitAttrs[name] {
		return true
	}
	if s.hasBuildSetting && ruleBuildSettingImplicitAttrs[name] {
		return true
	}
	return false
}

const maxClosedDictDepth = 8

// extractClosedDict extracts a statically closed string-keyed dictionary from
// a dict literal, a | merge of closed dicts, dict(...), or an immutable
// top-level module constant.
func extractClosedDict(e syntax.Expr, consts map[*syntax.Ident]syntax.Expr, depth int, visiting map[*syntax.Ident]bool) (map[string]syntax.Expr, bool) {
	if depth > maxClosedDictDepth {
		return nil, false
	}
	switch expr := unparen(e).(type) {
	case *syntax.DictExpr:
		out := make(map[string]syntax.Expr, len(expr.List))
		for _, item := range expr.List {
			entry, ok := item.(*syntax.DictEntry)
			if !ok {
				return nil, false
			}
			key, ok := stringLiteralValue(entry.Key)
			if !ok {
				return nil, false
			}
			out[key] = entry.Value
		}
		return out, true
	case *syntax.BinaryExpr:
		if expr.Op != syntax.PIPE {
			return nil, false
		}
		left, ok := extractClosedDict(expr.X, consts, depth+1, visiting)
		if !ok {
			return nil, false
		}
		right, ok := extractClosedDict(expr.Y, consts, depth+1, visiting)
		if !ok {
			return nil, false
		}
		for k, v := range right {
			left[k] = v
		}
		return left, true
	case *syntax.CallExpr:
		if !isUniversalOrPredeclaredIdent(expr.Fn, "dict") {
			return nil, false
		}
		pc := parseCallArgs(expr)
		if pc.hasStar || len(pc.pos) > 1 {
			return nil, false
		}
		out := make(map[string]syntax.Expr)
		if len(pc.pos) == 1 {
			base, ok := extractClosedDict(pc.pos[0], consts, depth+1, visiting)
			if !ok {
				return nil, false
			}
			for k, v := range base {
				out[k] = v
			}
		}
		for _, kw := range pc.kwOrder {
			out[kw.key.Name] = kw.val
		}
		for _, sk := range pc.starKw {
			extra, ok := extractClosedDict(sk, consts, depth+1, visiting)
			if !ok {
				return nil, false
			}
			for k, v := range extra {
				out[k] = v
			}
		}
		return out, true
	case *syntax.Ident:
		b, ok := expr.Binding.(*resolve.Binding)
		if !ok || b.First == nil || visiting[b.First] {
			return nil, false
		}
		rhs, ok := consts[b.First]
		if !ok {
			return nil, false
		}
		visiting[b.First] = true
		defer delete(visiting, b.First)
		return extractClosedDict(rhs, consts, depth+1, visiting)
	default:
		return nil, false
	}
}

func parseAttrSpec(e syntax.Expr, consts map[*syntax.Ident]syntax.Expr, depth int, visiting map[*syntax.Ident]bool) attrSpec {
	if depth > maxClosedDictDepth {
		return attrSpec{kind: attrKindUnknown}
	}
	if id, ok := unparen(e).(*syntax.Ident); ok {
		if b, ok := id.Binding.(*resolve.Binding); ok && b.First != nil && !visiting[b.First] {
			if rhs, ok := consts[b.First]; ok {
				visiting[b.First] = true
				defer delete(visiting, b.First)
				return parseAttrSpec(rhs, consts, depth+1, visiting)
			}
		}
		return attrSpec{kind: attrKindUnknown}
	}
	call, ok := unparen(e).(*syntax.CallExpr)
	if !ok {
		return attrSpec{kind: attrKindUnknown}
	}
	dot, ok := unparen(call.Fn).(*syntax.DotExpr)
	if !ok || !isPredeclaredIdent(dot.X, "attr") {
		return attrSpec{kind: attrKindUnknown}
	}
	switch dot.Name.Name {
	case "label":
		pc := parseCallArgs(call)
		if pc.hasStar || pc.hasKwarg {
			return attrSpec{
				kind:            attrKindLabel,
				allowSingleFile: triUnknown,
				executable:      triUnknown,
			}
		}
		asf := triFalse
		if asfArg, ok := pc.kw["allow_single_file"]; ok {
			// Verified against Bazel 9.4.0: passing allow_single_file with any
			// non-None value (True, False, [], [".txt"]) exposes ctx.file.<x>.
			if isBuiltinNone(asfArg.val) {
				asf = triUnknown
			} else {
				asf = triTrue
			}
		}
		exec := triFalse
		if execArg, ok := pc.kw["executable"]; ok {
			if v, ok := isBuiltinBool(execArg.val); ok {
				if v {
					exec = triTrue
				} else {
					exec = triFalse
				}
			} else {
				exec = triUnknown
			}
		}
		return attrSpec{
			kind:            attrKindLabel,
			allowSingleFile: asf,
			executable:      exec,
		}
	case "label_list":
		return attrSpec{kind: attrKindLabelList}
	case "label_keyed_string_dict":
		return attrSpec{kind: attrKindLabelKeyedStringDict}
	case "output":
		return attrSpec{kind: attrKindOutput}
	case "output_list":
		return attrSpec{kind: attrKindOutputList}
	case "string", "int", "bool", "string_list", "int_list", "string_dict", "string_list_dict", "license":
		return attrSpec{kind: attrKindNonLabel}
	default:
		return attrSpec{kind: attrKindUnknown}
	}
}

func extractRuleCallSchema(call *syntax.CallExpr, kind ruleKind, consts map[*syntax.Ident]syntax.Expr) (*ruleSchema, bool) {
	pc := parseCallArgs(call)
	if pc.hasStar || pc.hasKwarg {
		return nil, false
	}
	if _, hasParent := pc.kw["parent"]; hasParent {
		return nil, false
	}
	if _, hasInit := pc.kw["initializer"]; hasInit {
		return nil, false
	}

	schema := &ruleSchema{
		kind:  kind,
		attrs: make(map[string]mergedAttrSpec),
	}

	if attrsArg, hasAttrs := pc.kw["attrs"]; hasAttrs && !isBuiltinNone(attrsArg.val) {
		rawAttrs, ok := extractClosedDict(attrsArg.val, consts, 0, make(map[*syntax.Ident]bool))
		if !ok {
			return nil, false
		}
		for name, valExpr := range rawAttrs {
			spec := parseAttrSpec(valExpr, consts, 0, make(map[*syntax.Ident]bool))
			schema.attrs[name] = spec.toMerged()
		}
	}

	if kind == ruleKindBuild {
		if testArg, ok := pc.kw["test"]; ok {
			if v, isBool := isBuiltinBool(testArg.val); !isBool || v {
				schema.hasTest = true
			}
		}
		if execArg, ok := pc.kw["executable"]; ok {
			if v, isBool := isBuiltinBool(execArg.val); !isBool || v {
				schema.hasExecutable = true
			}
		}
		if bsArg, ok := pc.kw["build_setting"]; ok && !isBuiltinNone(bsArg.val) {
			schema.hasBuildSetting = true
		}
		// Only close ctx.outputs when outputs is explicitly a statically closed dict.
		if outArg, ok := pc.kw["outputs"]; ok && !isBuiltinNone(outArg.val) {
			if rawOuts, closed := extractClosedDict(outArg.val, consts, 0, make(map[*syntax.Ident]bool)); closed {
				schema.outputsClosed = true
				schema.outputs = make(map[string]bool, len(rawOuts))
				for name := range rawOuts {
					schema.outputs[name] = true
				}
			}
		}
	}

	return schema, true
}

func mergeRuleSchemas(base, next *ruleSchema) (*ruleSchema, bool) {
	if base.kind != next.kind {
		return nil, false
	}
	out := &ruleSchema{
		kind:            base.kind,
		attrs:           make(map[string]mergedAttrSpec, len(base.attrs)+len(next.attrs)),
		outputsClosed:   base.outputsClosed && next.outputsClosed,
		hasTest:         base.hasTest || next.hasTest,
		hasExecutable:   base.hasExecutable || next.hasExecutable,
		hasBuildSetting: base.hasBuildSetting || next.hasBuildSetting,
	}
	for k, v := range base.attrs {
		out.attrs[k] = v
	}
	for k, v := range next.attrs {
		if existing, exists := out.attrs[k]; exists {
			out.attrs[k] = mergeAttrSpecs(existing, v)
		} else {
			out.attrs[k] = v
		}
	}
	if out.outputsClosed {
		out.outputs = make(map[string]bool, len(base.outputs)+len(next.outputs))
		for k := range base.outputs {
			out.outputs[k] = true
		}
		for k := range next.outputs {
			out.outputs[k] = true
		}
	}
	return out, true
}

func implementationArgIdent(call *syntax.CallExpr) *syntax.Ident {
	pc := parseCallArgs(call)
	if implArg, ok := pc.kw["implementation"]; ok {
		id, _ := unparen(implArg.val).(*syntax.Ident)
		return id
	}
	if !pc.hasStar && len(pc.pos) > 0 {
		id, _ := unparen(pc.pos[0]).(*syntax.Ident)
		return id
	}
	return nil
}

func firstPositionalParamIdent(def *syntax.DefStmt) *syntax.Ident {
	if len(def.Params) == 0 {
		return nil
	}
	switch p := def.Params[0].(type) {
	case *syntax.Ident:
		return p
	case *syntax.BinaryExpr:
		if p.Op == syntax.EQ {
			id, _ := p.X.(*syntax.Ident)
			return id
		}
	}
	return nil
}

func checkRuleAttrContracts(f *syntax.File) []Diagnostic {
	stores := countBindingStores(f)
	mutated := collectMutatedBindings(f)
	consts := collectTopLevelImmutableConsts(f, stores, mutated)
	defs := collectSingleDefs(f, stores)

	// Collect all rule(...) and repository_rule(...) calls bound to private local defs,
	// and mark which ident nodes serve as their implementation argument.
	type implBinding struct {
		def     *syntax.DefStmt
		schema  *ruleSchema
		invalid bool
	}
	impls := make(map[*syntax.Ident]*implBinding)
	ruleImplArgNodes := make(map[*syntax.Ident]bool)

	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		var kind ruleKind
		switch {
		case isPredeclaredIdent(call.Fn, "rule"):
			kind = ruleKindBuild
		case isPredeclaredIdent(call.Fn, "repository_rule"):
			kind = ruleKindRepository
		default:
			return true
		}
		implID := implementationArgIdent(call)
		if implID == nil {
			return true
		}
		b, ok := implID.Binding.(*resolve.Binding)
		if !ok || b.First == nil {
			return true
		}
		def, ok := defs[b.First]
		if !ok || !strings.HasPrefix(def.Name.Name, "_") {
			return true
		}
		ruleImplArgNodes[implID] = true
		entry := impls[b.First]
		if entry == nil {
			entry = &implBinding{def: def}
			impls[b.First] = entry
		}
		if entry.invalid {
			return true
		}
		schema, closed := extractRuleCallSchema(call, kind, consts)
		if !closed {
			entry.invalid = true
			return true
		}
		if entry.schema == nil {
			entry.schema = schema
		} else {
			merged, ok := mergeRuleSchemas(entry.schema, schema)
			if !ok {
				entry.invalid = true
			} else {
				entry.schema = merged
			}
		}
		return true
	})

	if len(impls) == 0 {
		return nil
	}

	// If a private _impl escapes anywhere other than as implementation=_impl of
	// a predeclared rule/repository_rule (e.g. aspect, helper wrapper, direct call,
	// exported struct), skip it to guarantee zero false positives.
	syntax.Walk(f, func(n syntax.Node) bool {
		id, ok := n.(*syntax.Ident)
		if !ok {
			return true
		}
		b, ok := id.Binding.(*resolve.Binding)
		if !ok || b.First == nil {
			return true
		}
		entry := impls[b.First]
		if entry == nil || entry.invalid {
			return true
		}
		if id == b.First || ruleImplArgNodes[id] {
			return true
		}
		entry.invalid = true
		return true
	})

	var diagnostics []Diagnostic
	for _, entry := range impls {
		if entry.invalid || entry.schema == nil {
			continue
		}
		ctxParam := firstPositionalParamIdent(entry.def)
		if ctxParam == nil {
			continue
		}
		ctxBinding, ok := ctxParam.Binding.(*resolve.Binding)
		if !ok || ctxBinding.First == nil || stores[ctxBinding.First] != 1 {
			continue
		}
		diagnostics = append(diagnostics, checkRuleImplBody(entry.def, ctxBinding.First, entry.schema)...)
	}
	return diagnostics
}

func checkRuleImplBody(def *syntax.DefStmt, ctxFirst *syntax.Ident, schema *ruleSchema) []Diagnostic {
	isCtx := func(e syntax.Expr) bool {
		b := identBinding(e)
		return b != nil && b.First == ctxFirst
	}

	// Collect hasattr guards in _impl so guarded accesses are never flagged.
	type ctxGuard struct {
		accessor string // "" for hasattr(ctx, name), else "attr"/"file"/"files"/"executable"/"outputs"
		name     string
	}
	guarded := make(map[ctxGuard]bool)
	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			call, ok := n.(*syntax.CallExpr)
			if !ok || len(call.Args) != 2 || !isUniversalOrPredeclaredIdent(call.Fn, "hasattr") {
				return true
			}
			attrName, ok := stringLiteralValue(call.Args[1])
			if !ok {
				return true
			}
			if isCtx(call.Args[0]) {
				guarded[ctxGuard{accessor: "", name: attrName}] = true
				return true
			}
			if dot, ok := unparen(call.Args[0]).(*syntax.DotExpr); ok && isCtx(dot.X) {
				guarded[ctxGuard{accessor: dot.Name.Name, name: attrName}] = true
			}
			return true
		})
	}

	var diagnostics []Diagnostic
	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			switch node := n.(type) {
			case *syntax.DotExpr:
				// B14: ctx / repository_ctx confusion on direct ctx.<member>.
				if isCtx(node.X) {
					member := node.Name.Name
					if !guarded[ctxGuard{accessor: "", name: member}] {
						if diag, bad := checkCtxRepoConfusion(node, schema.kind); bad {
							diagnostics = append(diagnostics, diag)
						}
					}
					return true
				}
				// B1 & B2: ctx.<accessor>.<field>.
				inner, ok := unparen(node.X).(*syntax.DotExpr)
				if !ok || !isCtx(inner.X) {
					return true
				}
				accessor := inner.Name.Name
				field := node.Name.Name
				if guarded[ctxGuard{accessor: accessor, name: field}] {
					return true
				}
				if diag, bad := checkCtxAttrAccess(node, accessor, field, schema); bad {
					diagnostics = append(diagnostics, diag)
				}
			case *syntax.CallExpr:
				// B6: ctx.actions.run(..., executable = ctx.attr.<x>).
				if schema.kind != ruleKindBuild {
					return true
				}
				if diag, bad := checkRunExecutableIsTarget(node, isCtx, schema); bad {
					diagnostics = append(diagnostics, diag)
				}
			}
			return true
		})
	}
	return diagnostics
}

func checkCtxRepoConfusion(dot *syntax.DotExpr, kind ruleKind) (Diagnostic, bool) {
	member := dot.Name.Name
	switch kind {
	case ruleKindRepository:
		if member == "actions" || member == "outputs" {
			start, end := dot.Name.Span()
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "ctx-repo-ctx-confusion",
				Message:  fmt.Sprintf("repository_ctx has no %q attribute; %q belongs to build rule ctx", member, member),
			}, true
		}
	case ruleKindBuild:
		switch member {
		case "download", "download_and_extract", "execute", "which":
			start, end := dot.Name.Span()
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "ctx-repo-ctx-confusion",
				Message:  fmt.Sprintf("build rule ctx has no %q method; %q belongs to repository_ctx", member, member),
			}, true
		}
	}
	return Diagnostic{}, false
}

func checkCtxAttrAccess(dot *syntax.DotExpr, accessor, field string, schema *ruleSchema) (Diagnostic, bool) {
	start, end := dot.Name.Span()
	if schema.kind == ruleKindRepository {
		if accessor != "attr" {
			return Diagnostic{}, false
		}
		if _, declared := schema.attrs[field]; declared || schema.isImplicitAttr(field) {
			return Diagnostic{}, false
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown repository_rule attribute %q on ctx.attr", field),
		}, true
	}

	// Build rule accessors.
	switch accessor {
	case "attr":
		if _, declared := schema.attrs[field]; declared || schema.isImplicitAttr(field) {
			return Diagnostic{}, false
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown rule attribute %q on ctx.attr", field),
		}, true

	case "file":
		if spec, declared := schema.attrs[field]; declared {
			if spec.canBeFile {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("attribute %q is not accessible via ctx.file (requires attr.label with allow_single_file)", field),
			}, true
		}
		if schema.isImplicitAttr(field) {
			if strings.HasPrefix(field, "_") {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("implicit attribute %q is not accessible via ctx.file", field),
			}, true
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown rule attribute %q on ctx.file", field),
		}, true

	case "executable":
		if spec, declared := schema.attrs[field]; declared {
			if spec.canBeExecutable {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("attribute %q is not accessible via ctx.executable (requires attr.label with executable = True)", field),
			}, true
		}
		if schema.isImplicitAttr(field) {
			if strings.HasPrefix(field, "_") {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("implicit attribute %q is not accessible via ctx.executable", field),
			}, true
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown rule attribute %q on ctx.executable", field),
		}, true

	case "files":
		if spec, declared := schema.attrs[field]; declared {
			if spec.canBeFiles {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("non-label attribute %q is not accessible via ctx.files", field),
			}, true
		}
		if ruleImplicitFilesAttrs[field] {
			return Diagnostic{}, false
		}
		if schema.isImplicitAttr(field) {
			if strings.HasPrefix(field, "_") {
				return Diagnostic{}, false
			}
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "rule-attr-accessor-mismatch",
				Message:  fmt.Sprintf("non-label implicit attribute %q is not accessible via ctx.files", field),
			}, true
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown rule attribute %q on ctx.files", field),
		}, true

	case "outputs":
		if !schema.outputsClosed {
			return Diagnostic{}, false
		}
		if schema.outputs[field] {
			return Diagnostic{}, false
		}
		if field == "executable" && (schema.hasExecutable || schema.hasTest) {
			return Diagnostic{}, false
		}
		if spec, declared := schema.attrs[field]; declared && spec.canBeOutput {
			return Diagnostic{}, false
		}
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: SeverityError,
			Code:     "rule-unknown-attr",
			Message:  fmt.Sprintf("unknown rule output %q on ctx.outputs", field),
		}, true
	}

	return Diagnostic{}, false
}

func checkRunExecutableIsTarget(call *syntax.CallExpr, isCtx func(syntax.Expr) bool, schema *ruleSchema) (Diagnostic, bool) {
	runDot, ok := unparen(call.Fn).(*syntax.DotExpr)
	if !ok || runDot.Name.Name != "run" {
		return Diagnostic{}, false
	}
	actionsDot, ok := unparen(runDot.X).(*syntax.DotExpr)
	if !ok || actionsDot.Name.Name != "actions" || !isCtx(actionsDot.X) {
		return Diagnostic{}, false
	}
	pc := parseCallArgs(call)
	execArg, ok := pc.kw["executable"]
	if !ok {
		return Diagnostic{}, false
	}
	valDot, ok := unparen(execArg.val).(*syntax.DotExpr)
	if !ok {
		return Diagnostic{}, false
	}
	attrDot, ok := unparen(valDot.X).(*syntax.DotExpr)
	if !ok || attrDot.Name.Name != "attr" || !isCtx(attrDot.X) {
		return Diagnostic{}, false
	}
	attrName := valDot.Name.Name
	spec, declared := schema.attrs[attrName]
	if !declared || !spec.allProvenLabel {
		return Diagnostic{}, false
	}
	start, end := execArg.val.Span()
	return Diagnostic{
		Pos:      start,
		End:      end,
		Severity: SeverityError,
		Code:     "run-executable-is-target",
		Message:  fmt.Sprintf("ctx.actions.run executable passes Target from ctx.attr.%s (attr.label); use ctx.executable.%s or a File/FilesToRunProvider", attrName, attrName),
	}, true
}

// --- Rule 4 (B7): provider-unknown-field ---

type providerSchema struct {
	name   string
	fields map[string]bool
}

func extractProviderFields(e syntax.Expr, consts map[*syntax.Ident]syntax.Expr, depth int, visiting map[*syntax.Ident]bool) (map[string]bool, bool) {
	if depth > maxClosedDictDepth {
		return nil, false
	}
	switch expr := unparen(e).(type) {
	case *syntax.ListExpr:
		fields := make(map[string]bool, len(expr.List))
		for _, elem := range expr.List {
			s, ok := stringLiteralValue(elem)
			if !ok {
				return nil, false
			}
			fields[s] = true
		}
		return fields, true
	case *syntax.TupleExpr:
		fields := make(map[string]bool, len(expr.List))
		for _, elem := range expr.List {
			s, ok := stringLiteralValue(elem)
			if !ok {
				return nil, false
			}
			fields[s] = true
		}
		return fields, true
	case *syntax.DictExpr:
		fields := make(map[string]bool, len(expr.List))
		for _, item := range expr.List {
			entry, ok := item.(*syntax.DictEntry)
			if !ok {
				return nil, false
			}
			key, ok := stringLiteralValue(entry.Key)
			if !ok {
				return nil, false
			}
			fields[key] = true
		}
		return fields, true
	case *syntax.Ident:
		b, ok := expr.Binding.(*resolve.Binding)
		if !ok || b.First == nil || visiting[b.First] {
			return nil, false
		}
		rhs, ok := consts[b.First]
		if !ok {
			return nil, false
		}
		visiting[b.First] = true
		defer delete(visiting, b.First)
		return extractProviderFields(rhs, consts, depth+1, visiting)
	default:
		return nil, false
	}
}

func collectClosedProviders(f *syntax.File, stores map[*syntax.Ident]int, consts map[*syntax.Ident]syntax.Expr) map[*syntax.Ident]*providerSchema {
	providers := make(map[*syntax.Ident]*providerSchema)
	for _, stmt := range f.Stmts {
		assign, ok := stmt.(*syntax.AssignStmt)
		if !ok || assign.Op != syntax.EQ {
			continue
		}
		call, ok := unparen(assign.RHS).(*syntax.CallExpr)
		if !ok || !isPredeclaredIdent(call.Fn, "provider") {
			continue
		}
		pc := parseCallArgs(call)
		if pc.hasStar || pc.hasKwarg || len(pc.pos) > 3 {
			continue
		}
		// provider(doc = "", fields = None, init = None)
		var fieldsExpr syntax.Expr
		if fArg, ok := pc.kw["fields"]; ok {
			fieldsExpr = fArg.val
		} else if len(pc.pos) >= 2 {
			fieldsExpr = pc.pos[1]
		}
		if fieldsExpr == nil || isBuiltinNone(fieldsExpr) {
			continue
		}
		hasInit := false
		if iArg, ok := pc.kw["init"]; ok {
			if !isBuiltinNone(iArg.val) {
				hasInit = true
			}
		} else if len(pc.pos) >= 3 && !isBuiltinNone(pc.pos[2]) {
			hasInit = true
		}
		fields, closed := extractProviderFields(fieldsExpr, consts, 0, make(map[*syntax.Ident]bool))
		if !closed {
			continue
		}

		if !hasInit {
			// MyInfo = provider(fields = ...)
			id, ok := unparen(assign.LHS).(*syntax.Ident)
			if !ok {
				continue
			}
			b, ok := id.Binding.(*resolve.Binding)
			if !ok || b.First == nil || stores[b.First] != 1 {
				continue
			}
			providers[b.First] = &providerSchema{name: id.Name, fields: fields}
		} else {
			// _, _raw = provider(fields = ..., init = ...) -> track _raw only.
			var elems []syntax.Expr
			switch lhs := unparen(assign.LHS).(type) {
			case *syntax.TupleExpr:
				elems = lhs.List
			case *syntax.ListExpr:
				elems = lhs.List
			}
			if len(elems) != 2 {
				continue
			}
			rawID, ok := unparen(elems[1]).(*syntax.Ident)
			if !ok || rawID.Name == "_" {
				continue
			}
			b, ok := rawID.Binding.(*resolve.Binding)
			if !ok || b.First == nil || stores[b.First] != 1 {
				continue
			}
			providers[b.First] = &providerSchema{name: rawID.Name, fields: fields}
		}
	}
	return providers
}

func checkProviderUnknownFields(f *syntax.File) []Diagnostic {
	stores := countBindingStores(f)
	mutated := collectMutatedBindings(f)
	consts := collectTopLevelImmutableConsts(f, stores, mutated)
	providers := collectClosedProviders(f, stores, consts)
	if len(providers) == 0 {
		return nil
	}

	notTargets := collectNonTargets(f)
	var diagnostics []Diagnostic

	// 1. Check constructor calls: MyInfo(unknown_kw = ...).
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		b := identBinding(call.Fn)
		if b == nil || b.First == nil {
			return true
		}
		p := providers[b.First]
		if p == nil {
			return true
		}
		pc := parseCallArgs(call)
		if pc.hasKwarg {
			return true
		}
		for _, kw := range pc.kwOrder {
			if !p.fields[kw.key.Name] {
				start, end := kw.key.Span()
				diagnostics = append(diagnostics, Diagnostic{
					Pos:      start,
					End:      end,
					Severity: SeverityError,
					Code:     "provider-unknown-field",
					Message:  fmt.Sprintf("unknown field %q for provider %s", kw.key.Name, p.name),
				})
			}
		}
		return true
	})

	// 2. Check v.unknown_field inside each function where v is uniquely assigned
	// from MyInfo(...) or target[MyInfo] and not guarded by hasattr(v, "field").
	syntax.Walk(f, func(n syntax.Node) bool {
		def, ok := n.(*syntax.DefStmt)
		if !ok {
			return true
		}
		diagnostics = append(diagnostics, checkProviderFieldAccessInDef(def, stores, providers, notTargets)...)
		return true
	})

	return diagnostics
}

// collectNonTargets returns the variables whose x[MyInfo] is not known to read a provider
// of a target, because x can be a dict with providers as keys: globals, loaded names and
// variables that get a dict or the result of a call.
func collectNonTargets(f *syntax.File) map[*syntax.Ident]bool {
	vars := make(map[*syntax.Ident]bool)
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.LoadStmt:
			for _, id := range n.To {
				if b := identBinding(id); b != nil && b.First != nil {
					vars[b.First] = true
				}
			}
		case *syntax.AssignStmt:
			b := identBinding(n.LHS)
			if b != nil && b.First != nil && (b.Scope == resolve.Global || canBeDict(n.RHS)) {
				vars[b.First] = true
			}
		}
		return true
	})
	return vars
}

// canBeDict reports whether e is a dict or a call, which can return one. A getattr usually
// reads a target, as in getattr(ctx.attr, "dep").
func canBeDict(e syntax.Expr) bool {
	switch e := unparen(e).(type) {
	case *syntax.DictExpr:
		return true
	case *syntax.CallExpr:
		return !isUniversalOrPredeclaredIdent(e.Fn, "getattr")
	case *syntax.Comprehension:
		return e.Curly
	case *syntax.BinaryExpr: // a | b
		return canBeDict(e.X) || canBeDict(e.Y)
	case *syntax.CondExpr:
		return canBeDict(e.True) || canBeDict(e.False)
	}
	return false
}

func checkProviderFieldAccessInDef(def *syntax.DefStmt, stores map[*syntax.Ident]int, providers map[*syntax.Ident]*providerSchema, notTargets map[*syntax.Ident]bool) []Diagnostic {
	// Collect uniquely assigned variables bound to a tracked provider instance,
	// plus hasattr(v, "field") guards in this function.
	varProviders := make(map[*syntax.Ident]*providerSchema)
	type varGuard struct {
		binding *syntax.Ident
		field   string
	}
	guarded := make(map[varGuard]bool)

	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if _, isDef := n.(*syntax.DefStmt); isDef {
				return false
			}
			switch node := n.(type) {
			case *syntax.AssignStmt:
				if node.Op != syntax.EQ {
					return true
				}
				id, ok := unparen(node.LHS).(*syntax.Ident)
				if !ok {
					return true
				}
				b, ok := id.Binding.(*resolve.Binding)
				if !ok || b.First == nil || stores[b.First] != 1 {
					return true
				}
				if p := exprProviderSchema(node.RHS, providers, notTargets); p != nil {
					varProviders[b.First] = p
				}
			case *syntax.CallExpr:
				if len(node.Args) != 2 || !isUniversalOrPredeclaredIdent(node.Fn, "hasattr") {
					return true
				}
				vb := identBinding(node.Args[0])
				if vb == nil || vb.First == nil {
					return true
				}
				if field, ok := stringLiteralValue(node.Args[1]); ok {
					guarded[varGuard{binding: vb.First, field: field}] = true
				}
			}
			return true
		})
	}

	if len(varProviders) == 0 {
		return nil
	}

	var diagnostics []Diagnostic
	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if _, isDef := n.(*syntax.DefStmt); isDef {
				return false
			}
			dot, ok := n.(*syntax.DotExpr)
			if !ok {
				return true
			}
			vb := identBinding(dot.X)
			if vb == nil || vb.First == nil {
				return true
			}
			p := varProviders[vb.First]
			if p == nil {
				return true
			}
			field := dot.Name.Name
			if p.fields[field] || guarded[varGuard{binding: vb.First, field: field}] {
				return true
			}
			start, end := dot.Name.Span()
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "provider-unknown-field",
				Message:  fmt.Sprintf("unknown field %q on provider %s", field, p.name),
			})
			return true
		})
	}
	return diagnostics
}

func exprProviderSchema(e syntax.Expr, providers map[*syntax.Ident]*providerSchema, notTargets map[*syntax.Ident]bool) *providerSchema {
	switch expr := unparen(e).(type) {
	case *syntax.CallExpr:
		if b := identBinding(expr.Fn); b != nil && b.First != nil {
			return providers[b.First]
		}
	case *syntax.IndexExpr:
		// A dict can have providers as keys, as in {MyInfo: ...}[MyInfo].
		if canBeDict(expr.X) {
			return nil
		}
		if xb := identBinding(expr.X); xb != nil && notTargets[xb.First] {
			return nil
		}
		if b := identBinding(expr.Y); b != nil && b.First != nil {
			return providers[b.First]
		}
	}
	return nil
}

// --- Rule 5 (B8): callback-signature-mismatch ---

var bazelCallbackArity = map[string]int{
	"rule":             1,
	"repository_rule":  1,
	"module_extension": 1,
	"aspect":           2,
}

func checkCallbackSignatures(f *syntax.File) []Diagnostic {
	stores := countBindingStores(f)
	defs := collectSingleDefs(f, stores)
	if len(defs) == 0 {
		return nil
	}

	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		fnID, ok := unparen(call.Fn).(*syntax.Ident)
		if !ok {
			return true
		}
		wantArgs, tracked := bazelCallbackArity[fnID.Name]
		if !tracked || !isPredeclaredIdent(fnID, fnID.Name) {
			return true
		}
		implID := implementationArgIdent(call)
		if implID == nil {
			return true
		}
		b, ok := implID.Binding.(*resolve.Binding)
		if !ok || b.First == nil {
			return true
		}
		def := defs[b.First]
		if def == nil {
			return true
		}
		if msg := checkPositionalArity(def, fnID.Name, wantArgs); msg != "" {
			start, end := implID.Span()
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: SeverityError,
				Code:     "callback-signature-mismatch",
				Message:  msg,
			})
		}
		return true
	})
	return diagnostics
}

func checkPositionalArity(def *syntax.DefStmt, regFunc string, wantPos int) string {
	minPos := 0
	maxPos := 0
	kwOnly := false
	hasRequiredKwOnly := false

	for _, param := range def.Params {
		switch p := param.(type) {
		case *syntax.UnaryExpr:
			switch p.Op {
			case syntax.STAR:
				if p.X != nil {
					// Has *args: skip check.
					return ""
				}
				kwOnly = true
			case syntax.STARSTAR:
				// **kwargs neither accepts positional args nor adds required params.
			}
		case *syntax.BinaryExpr:
			if p.Op == syntax.EQ && !kwOnly {
				maxPos++
			}
		case *syntax.Ident:
			if kwOnly {
				hasRequiredKwOnly = true
			} else {
				minPos++
				maxPos++
			}
		}
	}

	if hasRequiredKwOnly {
		return fmt.Sprintf("%s implementation %q has a required keyword-only parameter that Bazel never passes", regFunc, def.Name.Name)
	}
	if wantPos < minPos || wantPos > maxPos {
		noun := "argument"
		if wantPos != 1 {
			noun = "arguments"
		}
		if minPos == maxPos {
			return fmt.Sprintf("%s implementation %q must accept %d positional %s, but takes %d", regFunc, def.Name.Name, wantPos, noun, minPos)
		}
		return fmt.Sprintf("%s implementation %q must accept %d positional %s, but takes %d to %d", regFunc, def.Name.Name, wantPos, noun, minPos, maxPos)
	}
	return ""
}
