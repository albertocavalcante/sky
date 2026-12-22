package buildtools

import (
	"bytes"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/tables"
)

// A trigger says what a file must contain before a check can report anything:
// of each list, one feature. Most files have the feature of few checks, so one
// walk of the tree saves most of the walks that the checks would make.
//
// A trigger may ask for less than the check does, never for more. A check without
// a trigger always runs. Each name in this table needs a source in triggerSources
// that makes the check report something with no other name of the same list, so a
// name that is missing here or not needed fails a test. The sources in the tests
// of buildtools show what an update adds.
type trigger [][]string

func needs(names ...string) trigger { return trigger{names} }

func (t trigger) and(names ...string) trigger { return append(t, names) }

// The features of a file are the names and operators in it, and these. The name
// of a feature here is not a possible name or operator.
const (
	aLoad = "load statement"
	// A load of a symbol for which buildtools has a table of allowed files.
	aRestrictedSymbol = "restricted symbol"
	aDef              = "def statement"
	aForStmt          = "for statement"
	aFor              = "for statement or clause"
	aReturn           = "return statement"
	aBranch           = "break or continue"
	aDict             = "dict"
	// Also a default value of a parameter, an annotated name and a type alias.
	anAssignment = "assignment"
	// Text in a comment or a string.
	skylarkInComment = "text skylark in a comment"
	skylarkInString  = "text skylark in a string"
	textLocation     = "text $(location"
	textPrivate      = "text internal or private"
)

var triggers = map[string]trigger{
	"allowed-symbol-load-locations":      needs(aRestrictedSymbol),
	"attr-applicable_licenses":           needs("applicable_licenses", "package_metadata").and(aDict),
	"attr-cfg":                           needs("attr").and("cfg"),
	"attr-license":                       needs("attr").and("license"),
	"attr-licenses":                      needs("licenses").and(aDict),
	"attr-non-empty":                     needs("attr").and("non_empty"),
	"attr-output-default":                needs("attr").and("output").and("default"),
	"attr-single-file":                   needs("attr").and("single_file"),
	"build-args-kwargs":                  needs("*", "**"),
	"bzl-visibility":                     needs(aLoad).and(textPrivate),
	"confusing-name":                     needs("I", "l", "O"),
	"constant-glob":                      needs("glob"),
	"ctx-actions":                        needs("new_file", "experimental_new_directory", "file_action", "action", "empty_action", "template_action"),
	"ctx-args":                           needs("add").and("before_each", "join_with", "map_fn"),
	"deprecated-function":                needs(aLoad),
	"depset-items":                       needs("depset"),
	"depset-iteration":                   needs("depset"),
	"depset-union":                       needs("depset"),
	"dict-concatenation":                 needs("+", "+="),
	"dict-method-named-arg":              needs("pop", "get", "setdefault").and("default"),
	"filetype":                           needs("FileType"),
	"function-docstring":                 needs(aDef),
	"function-docstring-args":            needs(aDef),
	"function-docstring-header":          needs(aDef),
	"function-docstring-return":          needs(aDef).and(aReturn),
	"git-repository":                     needs("git_repository", "new_git_repository"),
	"http-archive":                       needs("http_archive"),
	"integer-division":                   needs("/", "/="),
	"keyword-positional-params":          needs("all", "any", "tuple", "list", "len", "str", "repr", "bool", "int", "dir", "type", "hasattr", "getattr", "select").and("elements", "x", "hasattr", "getattr"),
	"list-append":                        needs("+="),
	"load":                               needs(aLoad),
	"make-location":                      needs(textLocation),
	"name-conventions":                   needs(anAssignment),
	"native-android":                     needs(tables.AndroidNativeRules...),
	"native-build":                       needs("native"),
	"native-cc-binary":                   needs("cc_binary"),
	"native-cc-common":                   needs("cc_common"),
	"native-cc-debug-package-info":       needs("DebugPackageInfo"),
	"native-cc-fdo-prefetch-hints":       needs("fdo_prefetch_hints"),
	"native-cc-fdo-profile":              needs("fdo_profile"),
	"native-cc-import":                   needs("cc_import"),
	"native-cc-info":                     needs("CcInfo"),
	"native-cc-library":                  needs("cc_library"),
	"native-cc-memprof-profile":          needs("memprof_profile"),
	"native-cc-objc-import":              needs("objc_import"),
	"native-cc-objc-library":             needs("objc_library"),
	"native-cc-propeller-optimize":       needs("propeller_optimize"),
	"native-cc-proto":                    needs("cc_proto_library"),
	"native-cc-shared-library":           needs("cc_shared_library"),
	"native-cc-shared-library-hint-info": needs("CcSharedLibraryHintInfo"),
	"native-cc-shared-library-info":      needs("CcSharedLibraryInfo"),
	"native-cc-test":                     needs("cc_test"),
	"native-cc-toolchain":                needs("cc_toolchain"),
	"native-cc-toolchain-suite":          needs("cc_toolchain_suite"),
	"native-java-binary":                 needs("java_binary"),
	"native-java-common":                 needs("java_common"),
	"native-java-import":                 needs("java_import"),
	"native-java-info":                   needs("JavaInfo"),
	"native-java-library":                needs("java_library"),
	"native-java-lite-proto":             needs("java_lite_proto_library"),
	"native-java-package-config":         needs("java_package_configuration"),
	"native-java-plugin":                 needs("java_plugin"),
	"native-java-plugin-info":            needs("JavaPluginInfo"),
	"native-java-proto":                  needs("java_proto_library"),
	"native-java-runtime":                needs("java_runtime"),
	"native-java-test":                   needs("java_test"),
	"native-java-toolchain":              needs("java_toolchain"),
	"native-package":                     needs("native").and("package"),
	"native-proto":                       needs("proto_library"),
	"native-proto-common":                needs("proto_common"),
	"native-proto-info":                  needs("ProtoInfo"),
	"native-proto-lang-toolchain":        needs("proto_lang_toolchain"),
	"native-proto-lang-toolchain-info":   needs("ProtoLangToolchainInfo"),
	"native-py":                          needs(tables.PyNativeRules...),
	"native-sh-binary":                   needs("sh_binary"),
	"native-sh-library":                  needs("sh_library"),
	"native-sh-test":                     needs("sh_test"),
	"output-group":                       needs("output_group"),
	"overly-nested-depset":               needs("depset").and(aForStmt),
	"package-name":                       needs("PACKAGE_NAME"),
	"package-on-top":                     needs("package"),
	"print":                              needs("print"),
	"provider-params":                    needs("provider"),
	"redefined-variable":                 needs(anAssignment),
	"repository-name":                    needs("REPOSITORY_NAME"),
	"return-value":                       needs(aDef).and(aReturn),
	"rule-impl-return":                   needs(aDef).and("rule").and("struct"),
	"skylark-comment":                    needs(skylarkInComment),
	"skylark-docstring":                  needs(skylarkInString),
	"string-iteration":                   needs(aFor, "all", "any", "reversed", "max", "min", "zip"),
	"uninitialized":                      needs(aDef).and(anAssignment, aForStmt),
	"unnamed-macro":                      needs(aDef),
	"unreachable":                        needs(aDef).and(aReturn, aBranch, "fail"),
	"unsorted-dict-items":                needs(aDict),
	"unused-variable":                    needs(aDef, anAssignment, aForStmt),
}

// watched has the features that some trigger asks for.
var watched = func() map[string]bool {
	all := make(map[string]bool)
	for _, t := range triggers {
		for _, names := range t {
			for _, name := range names {
				all[name] = true
			}
		}
	}
	return all
}()

// canReport reports whether the check can have a finding in the file.
func (s *fileState) canReport(rule string) bool {
	if s.features == nil {
		s.features = features(s.pristine, s.content)
	}
	return triggers[rule].holds(s.features)
}

// holds reports whether a file with these features has what the check needs.
func (t trigger) holds(features map[string]bool) bool {
	for _, names := range t {
		if !slices.ContainsFunc(names, func(name string) bool { return features[name] }) {
			return false
		}
	}
	return true
}

// features returns the features in watched that the file has.
func features(f *build.File, content []byte) map[string]bool {
	has := make(map[string]bool)
	add := func(name string) {
		if watched[name] {
			has[name] = true
		}
	}
	addText := func(name string, found bool) {
		if found {
			has[name] = true
		}
	}
	// An escape can hide text of a string.
	decoded := bytes.IndexByte(content, '\\') >= 0
	contains := func(text string) bool { return bytes.Contains(content, []byte(text)) }
	// Upstream's regular expression also takes the letter ſ for an s.
	skylark := bytes.Contains(bytes.ToLower(content), []byte("skylark")) || contains("ſ")
	addText(skylarkInComment, skylark)
	addText(skylarkInString, skylark || decoded)
	addText(textLocation, decoded || contains("$(location"))
	addText(textPrivate, decoded || contains("internal") || contains("private"))

	visit := func(expr build.Expr, stack []build.Expr) {
		switch x := expr.(type) {
		case *build.Ident:
			add(x.Name)
		case *build.TypedIdent, *build.TypeAliasStmt:
			has[anAssignment] = true
		case *build.DotExpr:
			add(x.Name)
		case *build.UnaryExpr:
			add(x.Op)
		case *build.BinaryExpr:
			add(x.Op)
		case *build.AssignExpr:
			add(x.Op)
			if len(stack) > 0 {
				if _, ok := stack[len(stack)-1].(*build.CallExpr); ok {
					return // a keyword argument
				}
			}
			has[anAssignment] = true
		case *build.DictExpr:
			has[aDict] = true
			for _, item := range x.List {
				if key, ok := item.Key.(*build.StringExpr); ok {
					add(key.Value)
				}
			}
		case *build.LoadStmt:
			has[aLoad] = true
			for _, from := range x.From {
				if _, ok := tables.AllowedSymbolLoadLocations[from.Name]; ok {
					has[aRestrictedSymbol] = true
				}
			}
		case *build.DefStmt:
			has[aDef] = true
			add(x.Name)
		case *build.ForStmt:
			has[aForStmt], has[aFor] = true, true
		case *build.ForClause:
			has[aFor] = true
		case *build.ReturnStmt:
			has[aReturn] = true
		case *build.BranchStmt:
			has[aBranch] = true
		}
	}
	build.Walk(f, visit)
	return has
}
