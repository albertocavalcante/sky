package gocompat

// failure is one cause and the programs that it breaks, by tool.
type failure struct {
	cause    string
	message  string            // a pattern for what the test reports; other messages are new
	issue    int               // in github.com/albertocavalcante/sky
	programs map[string]string // tool to program names
}

// known only gets shorter: remove an entry together with the fix. The number at
// the end of a name counts the programs of one test file of starlark-go.
var known = []failure{
	{"skyfmt moves, merges or sorts load statements", `^loads are moved, merged or sorted`, 483, map[string]string{
		"skyfmt-buildtools": "buildifier_disable load_after_call load_in_order_same load_mid load_rebind_format " +
			"load_same_far load_twice_same load_two load_two_order resolve_resolve_39 " +
			"resolve_resolve_40 resolve_resolve_41 resolve_resolve_42 resolve_resolve_43 " +
			"starlark_assign_37 starlark_assign_38 starlark_assign_39 starlark_assign_40 " +
			"starlark_assign_41 starlark_assign_42 starlark_math_0 syntax_errors_35 syntax_scan_0",
	}},
	{"skyfmt indents docstrings again, which changes their text", `^the indentation in a docstring changes`, 481, map[string]string{
		"skyfmt-buildtools": "crlf_doc docstring_esc docstring_nested docstring_two",
	}},
	{"tab indentation is refused", `^(refused: )?in line " *\\t.*(syntax error near|unexpected indentation)`, 480, map[string]string{
		"skyfmt-buildtools": "starlark_recursion_0 starlark_while_0 syntax_errors_13 syntax_errors_14 tab_eight tab_mixed",
		"skylint":           "starlark_recursion_0 starlark_while_0 syntax_errors_13 syntax_errors_14 tab_eight tab_mixed",
		"skyquery":          "starlark_recursion_0 starlark_while_0 syntax_errors_13 syntax_errors_14 tab_eight tab_mixed",
	}},
	{"bytes literals are refused", `bytes literal`, 480, map[string]string{
		"skyfmt-buildtools": "bytes_fmt rawbytes starlark_bytes_0",
		"skylint":           "bytes_fmt rawbytes starlark_bytes_0",
		"skyls-outline":     "bytes_fmt rawbytes starlark_bytes_0",
		"skyquery":          "bytes_fmt rawbytes starlark_bytes_0",
	}},
	{"a float like 1.e3 is refused", `floating-point exponent without fractional digits`, 480, map[string]string{
		"skyfmt-buildtools": "floats",
		"skylint":           "floats",
		"skyls-outline":     "floats",
		"skyquery":          "floats",
	}},
	{"a number directly before a keyword is refused", `in line "x = 1if True .*syntax error near True`, 480, map[string]string{
		"skyfmt-buildtools": "ident_op_adj",
		"skylint":           "ident_op_adj",
		"skyls-outline":     "ident_op_adj",
		"skyquery":          "ident_op_adj",
	}},
	{"a line continuation with CRLF in a string is refused", `unexpected newline in string`, 481, map[string]string{
		"skyfmt-buildtools": "cr_in_string",
		"skylint":           "cr_in_string",
		"skyls-outline":     "cr_in_string",
		"skyquery":          "cr_in_string",
	}},
	{"while is refused by parsers that do not know it", `in line "( |\\t)*while .*syntax error near|unsupported Starlark statement: while`, 481, map[string]string{
		"skyfmt-buildtools": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 while_ " +
			"while_fn",
		"skyfmt-cst": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 starlark_while_0 while_ " +
			"while_fn",
		"skylint": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 while_ " +
			"while_fn",
		"skyls-outline": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 starlark_while_0 while_ " +
			"while_fn",
		"skyquery": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 while_ " +
			"while_fn",
	}},
	{"while cannot be switched on", `does not support while loops|while loop not within a function`, 456, map[string]string{
		"skycheck": "resolve_resolve_21 resolve_resolve_22 resolve_resolve_23 starlark_while_0 while_ " +
			"while_fn",
		"skytest": "resolve_resolve_21 starlark_while_0 while_ while_fn",
	}},
	{"recursion cannot be switched on", `called recursively`, 456, map[string]string{
		"skytest": "recursion starlark_function_7 starlark_recursion_0",
	}},
	{"top-level statements cannot be switched on", `(for loop|if statement) not within a function`, 456, map[string]string{
		"skycheck": "resolve_resolve_19 resolve_resolve_20 top_for top_if",
		"skytest":  "resolve_resolve_19 resolve_resolve_20 top_for top_if",
	}},
	{"rebinding of globals cannot be switched on", `cannot reassign`, 456, map[string]string{
		"skycheck": "aug_top load_dup_mod_diff load_rebind load_twice_same rebind redefined " +
			"resolve_resolve_11 resolve_resolve_3 resolve_resolve_35 resolve_resolve_36 " +
			"resolve_resolve_39 resolve_resolve_4 resolve_resolve_40 resolve_resolve_41 " +
			"resolve_resolve_42 starlark_assign_35 starlark_assign_37 starlark_assign_38 " +
			"syntax_errors_2 syntax_errors_35 top_if",
		"skytest": "aug_top load_dup_mod_diff load_rebind load_twice_same rebind redefined " +
			"resolve_resolve_11 resolve_resolve_3 resolve_resolve_35 resolve_resolve_36 " +
			"resolve_resolve_39 resolve_resolve_4 resolve_resolve_40 resolve_resolve_41 " +
			"resolve_resolve_42 starlark_assign_35 starlark_assign_37 starlark_assign_38 " +
			"syntax_errors_2 syntax_errors_35",
	}},
	{"a name that a lambda uses later is called uninitialized", `^judge this finding.*uninitialized 67:25=self`, 481, map[string]string{
		"skylint": "starlarkstruct_struct_0",
	}},
	{"skyrepl refuses set", `does not support sets`, 481, map[string]string{
		"skyrepl": "set",
	}},
}
