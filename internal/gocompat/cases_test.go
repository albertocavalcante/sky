package gocompat

import "strings"

// cases are small programs that starlark-go accepts, for syntax and layout that
// its own test files do not cover. Names are keys of the known failures.
var cases = map[string]string{
	"annot_none": "x = 1\n",
	"attr": "attr = struct(label=host, string=host)\n" +
		"x = attr.label(\"x\", cfg=\"host\")\n",
	"aug": "def f(x):\n" +
		"    x += 1\n" +
		"    x -= 1\n" +
		"    x *= 2\n" +
		"    x //= 2\n" +
		"    x /= 2\n" +
		"    x %= 2\n" +
		"    x &= 1\n" +
		"    x |= 1\n" +
		"    x ^= 1\n" +
		"    x <<= 1\n" +
		"    x >>= 1\n" +
		"    return x\n",
	"aug_top": "x = 1\n" +
		"x += 1\n",
	"backslash_comment": "x = [1, # c\n" +
		" 2]\n",
	"backslash_eof": "x = 1 + \\\n" +
		"    2\n",
	"bigint": "x = 123456789012345678901234567890\n",
	"buildifier_disable": "# buildifier: disable=all\n" +
		"x = 1\n" +
		"load(\"a.star\", \"a\")\n" +
		"host(a)\n",
	"buildifier_leave": "x = [\n" +
		"    # do not sort\n" +
		"    \"b\", \"a\"]\n",
	"bytes_fmt": "x = [b'a\"b', rb'\\d', b'\\xff']\n",
	"call_star": "def g(*a, **k): return a\n" +
		"_ = g(*[1], **{})\n",
	"chain_cmp": "x = (1 < 2) == True\n",
	"cmp_parens": "x = (1 == 2) == False\n" +
		"y = 1 in ([1])\n" +
		"z = (1 < 2) and (3 or 4)\n",
	"comment_blocks": "# c1\n" +
		"\n" +
		"# c2\n" +
		"x = 1 # c3\n" +
		"# c4\n" +
		"\n" +
		"\n" +
		"# c5\n" +
		"y = [\n" +
		"    # c6\n" +
		"    1, # c7\n" +
		"    # c8\n" +
		"]\n" +
		"# c9",
	"comment_only": "# hi\n",
	"comp": "x = [a for a in [1] if a for b in [2]]\n" +
		"y = {k: v for k, v in [(1, 2)]}\n",
	"cond_chain": "x = 1 if True else 2 if False else 3\n",
	"confusing": "def f():\n" +
		"    l = 1\n" +
		"    O = 2\n" +
		"    return l + O\n" +
		"_ = f()\n",
	"cr_in_string": "x = \"a\\\r\n" +
		"b\"\n",
	"crlf": "def f():\r\n" +
		"    return 1\r\n",
	"crlf_doc": "def f():\r\n" +
		"  \"\"\"a\r\n" +
		"  b\r\n" +
		"  \"\"\"\r\n" +
		"  return 1\r\n",
	"ctx": "def _impl(ctx):\n" +
		"    return ctx.actions\n" +
		"_ = _impl(struct(actions=1))\n",
	"deep_if": "def f(x):\n" +
		"    if x == 1:\n" +
		"        return 1\n" +
		"    else:\n" +
		"        if x == 2:\n" +
		"            return 2\n" +
		"        else:\n" +
		"            return 3\n" +
		"_ = f(2)\n",
	"depset_like": "def depset(x):\n" +
		"    return x\n" +
		"def f():\n" +
		"    x = depset([1])\n" +
		"    return x + [2]\n" +
		"_ = f()\n",
	"dict_concat": "x = {\"a\": 1} | {\"b\": 2}\n",
	"dict_method": "def f():\n" +
		"    for k, v in {\"a\": 1}.items():\n" +
		"        host(k, v)\n" +
		"    for k in {\"a\": 1}.keys():\n" +
		"        host(k)\n" +
		"_ = f()\n",
	"dict_trailing": "x = {1: 2, 3: 4,}\n",
	"dictorder":     "x = {\"b\": host(1), \"a\": host(2)}\n",
	"docstring": "\"\"\"doc\"\"\"\n" +
		"\n" +
		"def f():\n" +
		"    \"\"\"d\"\"\"\n",
	"docstring_esc": "def f():\n" +
		"  \"\"\"One \\t.\n" +
		"  Two \\\\ x\"\"\"\n" +
		"  return 1\n",
	"docstring_nested": "def f():\n" +
		"  def g():\n" +
		"    \"\"\"One.\n" +
		"\n" +
		"    Two.\n" +
		"    \"\"\"\n" +
		"    return 1\n" +
		"  return g\n" +
		"host(f)\n",
	"docstring_sq": "def f():\n" +
		"  '''One \"\"\" x.'''\n" +
		"  return 1\n",
	"docstring_top": "\"\"\"  Doc.\n" +
		"   more\n" +
		"\"\"\"\n" +
		"host(1)\n",
	"docstring_two": "def f():\n" +
		"  \"\"\"One.\n" +
		"\n" +
		"  Two.\n" +
		"    Three.\n" +
		"  \"\"\"\n" +
		"  return 1\n" +
		"host(f)\n",
	"dot_int": "x = [1].index(1)\n",
	"else_elif": "def f(x):\n" +
		"    if x == 1:\n" +
		"        return 1\n" +
		"    elif x == 2:\n" +
		"        return 2\n" +
		"    return 0\n" +
		"_ = f(2)\n",
	"else_if": "def f(x):\n" +
		"    if x: return 1\n" +
		"    elif not x: return 2\n" +
		"    else: return 3\n",
	"empty": "",
	"empty_forms": "x = []\n" +
		"y = [\n" +
		"]\n" +
		"z = {\n" +
		"}\n" +
		"w = (\n" +
		")\n" +
		"host(\n" +
		")\n",
	"esc_x":       "x = \"\\x41\\u00e9\\U0001F600\\101\"\n",
	"float_forms": "x = [1., .5, 1E5, 1.5e+3, 0.10, 00.5, 1e05]\n",
	"floats":      "x = [1.5, .5, 1., 1e3, 1.e3, 1E-3, 0.0]\n",
	"for_tuple": "def f():\n" +
		"    for x in 1, 2:\n" +
		"        pass\n",
	"formfeed_ws": "x = 1   \n" +
		"\n" +
		"\n" +
		"\n" +
		"y = 2\n",
	"hex_oct_bin":  "x = [0xFF, 0o17, 0b11, 0Xa, 0O7, 0B1]\n",
	"ident_op_adj": "x = 1if True else 2\n",
	"index_tuple": "def f(d):\n" +
		"    return d[1, 2]\n",
	"int_div": "def f(x):\n" +
		"    return x / 2\n" +
		"_ = f(3)\n",
	"kw_order": "def g(**k):\n" +
		"    return k\n" +
		"x = g(z=host(1), a=host(2), name=host(3), srcs=[\"b\", \"a\"], deps=[\":z\", \"//a\"])\n",
	"lambda_cond":     "f = lambda: 1 if True else 2\n",
	"lambda_defaults": "f = lambda x, y=2, *a, **k: x\n",
	"line_cont_str": "x = \"a\" + \\\n" +
		"    \"b\"\n",
	"list_append": "def f():\n" +
		"    x = []\n" +
		"    x += [1]\n" +
		"    y = x\n" +
		"    y += [2]\n" +
		"    return x\n" +
		"_ = f()\n",
	"load_after_call": "host(\"setup\")\n" +
		"load(\"a.star\", \"a\")\n" +
		"host(a)\n",
	"load_dup_mod_diff": "load(\"b.star\", x=\"b\")\n" +
		"load(\"c.star\", x=\"c\")\n" +
		"host(x)\n",
	"load_in_order_same": "load(\"b.star\", \"b\")\n" +
		"x = 1\n" +
		"load(\"b.star\", \"c\")\n" +
		"_ = [b, c]\n",
	"load_mid": "x = 1\n" +
		"load(\"a.star\", \"y\")\n" +
		"_ = y\n",
	"load_rebind": "load(\"a.star\", \"x\")\n" +
		"x = 2\n",
	"load_rebind_format": "x = 1\n" +
		"load(\"b.star\", \"x\")\n" +
		"host(x)\n",
	"load_reexport_tail": "load(\"b.star\", _b=\"b\")\n" +
		"b = _b\n",
	"load_same_far": "load(\"b.star\", \"b\")\n" +
		"host(1)\n" +
		"load(\"b.star\", \"c\")\n" +
		"host(b, c)\n",
	"load_trailing": "load(\"a.star\", \"x\", y=\"z\",)\n" +
		"_ = [x, y]\n",
	"load_twice_same": "load(\"b.star\", \"b\")\n" +
		"load(\"b.star\", \"b\")\n" +
		"host(b)\n",
	"load_two": "load(\"b.star\", \"b\")\n" +
		"load(\"a.star\", \"a\")\n" +
		"_ = [a, b]\n",
	"load_two_order": "load(\"b.star\", \"b\")\n" +
		"load(\"a.star\", \"a\")\n" +
		"host(a, b)\n",
	"load_unused": "load(\"b.star\", \"b\")\n" +
		"host(1)\n",
	"load_unused_part": "load(\"b.star\", \"b\", \"c\")\n" +
		"host(b)\n",
	"long_not":    "x = not not True\n",
	"longline":    "x = \"" + strings.Repeat("a", 200) + "\" + \"" + strings.Repeat("b", 100) + "\"\n",
	"matmul_name": "async_ = 1\n",
	"multiline_str_plus": "x = (\"a\" +\n" +
		"     \"b\" + \"c\")\n",
	"name_label": "def go_library(**k):\n" +
		"    return k\n" +
		"y = go_library(name=\"x\", deps=[\"//foo:foo\", \"@bar//:bar\"], tags=[\"b\", \"a\"])\n",
	"native": "native = struct(cc_library=host, glob=host, sh_test=host, java_library=host)\n" +
		"native.cc_library(1)\n" +
		"native.java_library(2)\n",
	"nested_def": "def f():\n" +
		"    def g():\n" +
		"        return 1\n" +
		"    return g\n",
	"nested_lambda": "f = lambda x: lambda y: x + y\n",
	"no_effect": "def f():\n" +
		"    host(1) == 2\n" +
		"    [host(3)]\n" +
		"    1\n" +
		"    return 2\n" +
		"_ = f()\n",
	"no_newline": "x = 1",
	"notin":      "x = 1 not in [2]\n",
	"nul_str":    "x = \"\\0\"\n",
	"octal":      "x = [0o17, 0O17, 0xaB, 0b101, 0XFF]\n",
	"oneline_def": "def f(): return 1\n" +
		"def g(): pass\n" +
		"_ = f()\n",
	"oneline_if": "def f(x):\n" +
		"    if x: return 1\n" +
		"    else: return 2\n" +
		"_ = f(1)\n",
	"ops":        "x = (1 // 2, 1 / 2, 1 % 2, 1 & 2, 1 | 2, 1 ^ 2, 1 << 2, 8 >> 1)\n",
	"paren_expr": "x = ((1))\n",
	"parens": "x = (1 + 2) * 3\n" +
		"y = 1 - (2 - 3)\n" +
		"z = (1, (2))\n" +
		"w = not (1 == 2)\n" +
		"v = (not True) == False\n" +
		"u = -(-1)\n" +
		"t = (lambda: 1)()\n" +
		"s = (1 if True else 2) + 1\n",
	"pass_semi": "def f(): pass; return 1\n",
	"percent":   "x = \"%s %d\" % (\"a\", 1)\n",
	"quotes":    "x = ['a\"b', 'it\\'s', \"it's\", '\\n', r'\\n\"', '\\x41', '\\a', \"\\'\", '\\\"']\n",
	"quotes2":   "x = ['''a'b\"c''', '''a\"''', r'a\\'b', r\"a\\\"b\"]\n",
	"raw":       "x = r\"\\d\"\n",
	"rawbytes":  "x = rb\"\\d\"\n",
	"rebind": "x = 1\n" +
		"x = 2\n",
	"recursion": "def f(n):\n" +
		"    return f(n - 1) if n else 0\n" +
		"_ = f(3)\n",
	"redefined": "x = 1\n" +
		"x = 2\n" +
		"host(x)\n",
	"reorder_args": "def g(*a, **k):\n" +
		"    return a, k\n" +
		"x = g(a=host(1), b=host(2), *host([3]), **host({\"z\": 4}))\n",
	"reserved_names": "def f(is_, nonlocal_):\n" +
		"    return is_\n",
	"return_none": "def f():\n" +
		"    return\n",
	"rulelike": "def cc_library(**k):\n" +
		"    return k\n" +
		"x = cc_library(name=\"a\", srcs=[\"b.cc\", \"a.cc\"], deps=[\":b\", \"//a:a\"], visibility=[\"//b\", \"//a\"])\n",
	"semi":    "x = 1; y = 2;\n",
	"semis":   "x = 1; y = 2; host(x, y)\n",
	"set_top": "x = set([1, 2]) | set([3])\n",
	"singlequote": "x = 'a\"b'\n" +
		"y = 'it\\'s'\n",
	"slice": "x = [1, 2, 3][::2]\n" +
		"y = [1, 2][-1:]\n",
	"sort_kwargs": "def f(**k): return k\n" +
		"x = f(srcs=[1], name=\"a\", deps=[\"b\", \"a\"])\n",
	"sort_list": "deps = [\"b\", \"a\"]\n" +
		"def f(**k): return k\n" +
		"x = f(deps=[\"b\", \"a\"], srcs=[\"z\", \":y\"])\n",
	"star_args_kwonly": "def f(*args, b):\n" +
		"    return b\n",
	"star_kwonly": "def f(a, *, b, c=1):\n" +
		"    return b\n",
	"str_crlf": "x = \"\"\"a\r\n" +
		"b\"\"\"\r\n",
	"str_nonascii": "x = \"\\u00e9\\U0001F600é\"\n",
	"str_trailing_ws": "x = \"\"\"a  \n" +
		"b\t\n" +
		"\"\"\"\n",
	"strconcat": "x = (\"a\" +\n" +
		"     \"b\")\n",
	"string_iter": "x = [c for c in \"ab\".elems()]\n" +
		"y = \"a\".elem_ords()\n" +
		"z = \"é\".codepoints()\n",
	"struct_args": "x = struct(b=1, a=2)\n" +
		"host(x)\n",
	"tab_eight": "def f():\n" +
		"        if True:\n" +
		"\t    return 1\n" +
		"        return 2\n",
	"tab_mixed": "def f():\n" +
		"\tif True:\n" +
		"\t\treturn 1\n" +
		"\treturn 2\n",
	"top_for": "for i in [1]:\n" +
		"    pass\n",
	"top_if": "if True:\n" +
		"    x = 1\n" +
		"else:\n" +
		"    x = 2\n",
	"triple": "x = \"\"\"a\n" +
		"  b\n" +
		"\"\"\"\n",
	"triple_in_call": "host(\"\"\"a\n" +
		"   b\n" +
		"  c\"\"\")\n",
	"tuple_assign": "a, (b, c) = 1, (2, 3)\n" +
		"[d, e] = [4, 5]\n",
	"tuple_noparen": "x = 1, 2\n" +
		"a, b = x\n" +
		"for_ = [p + q for p, q in [(1, 2)]]\n",
	"unary": "x = [-1, +1, ~1, not True, - - 1]\n",
	"unicode_ident": "é = 1\n" +
		"变量 = 2\n",
	"unreachable": "def f():\n" +
		"    return 1\n" +
		"    host(2)\n" +
		"_ = f()\n",
	"unsorted_dict": "d = {\"b\": 1, \"a\": 2, \"c\": 3}\n" +
		"host(d)\n",
	"unused_var": "def f():\n" +
		"    x = host(1)\n" +
		"    return 2\n" +
		"_ = f()\n",
	"while_": "def f():\n" +
		"  x=0\n" +
		"  while x<3: x+=1\n" +
		"  return x\n" +
		"_ = f()\n",
	"while_fn": "def f():\n" +
		"    while True:\n" +
		"        break\n",
}
