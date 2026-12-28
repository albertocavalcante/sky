package gocompat

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"go.starlark.net/syntax"
)

// finding is one that skylint reports, or a warning of skycheck.
type finding struct {
	rule, message string
	line, column  int
}

// sameFindings compares findings with the ones that were judged to be true, in
// expectedFindings. Every program works, so a finding must not say that it does
// not, but it can say that a name is unused or that a docstring is missing.
func (c check) sameFindings(tool string, findings []finding) {
	c.t.Helper()
	want := slices.Clone(findingsByProgram()[tool+" "+c.id])
	if start := c.noDocstring(); tool == "skylint" && start != "" {
		want = append(want, "module-docstring "+start)
	}
	for _, f := range findings {
		text := fmt.Sprintf("%s %d:%d", f.rule, f.line, f.column)
		if f.rule != "module-docstring" {
			if parts := strings.SplitN(f.message, `"`, 3); len(parts) == 3 {
				text += "=" + parts[1]
			}
		}
		if i := slices.Index(want, text); i >= 0 {
			want = slices.Delete(want, i, i+1)
			continue
		}
		c.fail(tool, "judge this finding, and add it to findings_test.go if it is true: %s: %s", text, f.message)
	}
	for _, text := range want {
		c.fail(tool, "a finding is gone: %s", text)
	}
}

// noDocstring is the place of the first statement if that is not a docstring.
func (c check) noDocstring() string {
	f, err := allOptions.Parse("x.star", c.src, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	if len(f.Stmts) == 0 {
		return ""
	}
	if stmt, ok := f.Stmts[0].(*syntax.ExprStmt); ok {
		if text, ok := stmt.X.(*syntax.Literal); ok && text.Token == syntax.STRING {
			return ""
		}
	}
	start, _ := f.Stmts[0].Span()
	return fmt.Sprintf("%d:%d", start.Line, start.Col)
}

// findingsByProgram reads expectedFindings: "tool program" to "rule line:column=name".
var findingsByProgram = sync.OnceValue(func() map[string][]string {
	expected := map[string][]string{}
	for line := range strings.Lines(expectedFindings) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		key := fields[0] + " " + fields[2]
		for _, at := range fields[3:] {
			expected[key] = append(expected[key], fields[1]+" "+at)
		}
	}
	return expected
})

// expectedFindings has a line for each tool, rule and program: the places and the
// first name in the message. Each was compared with the program. The rule
// module-docstring is left out, because noDocstring can tell.
//
// Two groups are true but not helpful: "remove it" for the name _, which a
// program uses to discard a value, and for the parameters of a function that has
// to accept them.
const expectedFindings = `
skycheck duplicate-dict-key starlark_dict_2 5:5=one
skycheck format-percent-mismatch starlark_float_0 393:30=%v
skycheck format-percent-mismatch syntax_scan_0 297:22
skycheck type-error resolve_resolve_19 4:10=Literal[
skycheck type-error resolve_resolve_20 3:10=Literal[
skycheck type-error resolve_resolve_9 3:17=Literal[
skycheck type-error starlark_assign_1 1:13=Literal[1]
skycheck type-error starlark_assign_10 1:13=Literal[1]
skycheck type-error starlark_assign_15 1:6=Literal[1]
skycheck type-error starlark_assign_2 1:10
skycheck type-error starlark_assign_3 1:10
skycheck type-error starlark_assign_4 1:13
skycheck type-error starlark_assign_5 1:10
skycheck type-error starlark_assign_6 1:6=Literal[1]
skycheck type-error starlark_assign_7 1:6
skycheck type-error starlark_assign_8 1:6
skycheck type-error starlark_bytes_0 139:22=+ 140:22=+
skycheck type-error starlark_dict_0 15:22=+
skycheck type-error starlark_dict_4 27:22=| 68:5=|
skycheck type-error starlark_float_0 22:34=float 223:22=Literal[ 225:22=range
skycheck type-error starlark_list_0 47:22=+ 48:22=+ 151:5=+
skycheck type-error starlark_misc_7 15:22=+ 16:22=+ 17:22=+
skycheck type-error starlark_set_0 46:23=+ 51:23=| 204:23=set[int]
skycheck type-error starlark_string_0 26:22=* 145:31 146:32 147:32 147:35 155:22=in 409:14=Literal[ 419:22=| 426:34=Literal[ 472:22=starts_with 473:22=StartsWith 474:22=fin
skycheck type-error syntax_scan_0 668:20=+ 893:13=+ 1015:13=+ 1119:13=+
skycheck unhashable-element starlark_dict_1 5:5
skycheck unused load_rebind 1:17=x
skycheck unused load_unused 1:17=b
skycheck unused load_unused_part 1:22=c
skycheck unused resolve_resolve_10 5:8=inner
skycheck unused resolve_resolve_11 8:4=x
skycheck unused starlark_assign_18 6:5=a 6:8=b
skycheck unused starlark_assign_27 5:4=x
skycheck unused starlark_benchmark_0 63:13=a 151:5=l
skycheck unused starlark_dict_4 3:32=freeze
skycheck unused starlark_function_8 4:5=x 13:9=inner
skycheck unused starlark_list_0 144:5=a_list
skycheck unused starlark_misc_5 3:22=assert 3:32=matches
skycheck unused starlark_misc_6 2:22=len
skycheck unused starlark_misc_8 1:22=froze
skycheck unused starlark_set_0 129:5=s 135:5=s 141:5=s
skycheck unused syntax_errors_31 1:12=x
skycheck unused syntax_errors_35 3:16=y2 4:11=x2 4:20=y
skycheck unused syntax_errors_40 2:17=x
skycheck unused syntax_scan_0 17:40=go_repositories 18:41=go_repository 18:58=new_go_repository 19:37=go_prefix
skycheck unused unused_var 2:5=x
skylint confusing-name confusing 2:5 3:5
skylint confusing-name starlark_assign_19 26:5
skylint confusing-name starlark_benchmark_0 151:5 158:5 165:5
skylint confusing-name starlark_function_3 9:16 12:13 13:7
skylint confusing-name starlark_misc_7 5:1
skylint function-docstring aug 1:1=f
skylint function-docstring deep_if 1:1=f
skylint function-docstring else_elif 1:1=f
skylint function-docstring else_if 1:1=f
skylint function-docstring list_append 1:1=f
skylint function-docstring resolve_resolve_12 1:1=f
skylint function-docstring starlark_assign_20 4:1=assignment
skylint function-docstring starlark_assign_21 5:1=f
skylint function-docstring starlark_benchmark_0 14:1=bench_calling
skylint function-docstring starlark_control_0 5:1=controlflow 35:1=loops 57:1=fib
skylint function-docstring starlark_dict_0 181:1=test_delete
skylint function-docstring starlark_dict_4 31:1=test_dict_union_assignment
skylint function-docstring starlark_float_0 383:1=checkhash 475:1=checktypes
skylint function-docstring starlark_function_7 17:1=c
skylint function-docstring starlark_int_0 34:1=division 48:1=remainder 62:1=compound 217:1=comparisons
skylint function-docstring starlark_list_0 119:1=list_extend
skylint function-docstring starlark_set_0 164:1=test_set_augmented_assign
skylint function-docstring starlark_string_0 376:1=test_predicates
skylint function-docstring-args starlark_bazel_0 93:5=b
skylint function-docstring-args starlark_benchmark_0 57:5=b 149:5=b 156:5=b 163:5=b
skylint function-docstring-args syntax_scan_0 75:5=ctx 275:5=ctx 534:5=ctx 925:5=copts 1276:5=toolchain 1288:10=deps 1289:10=data
skylint function-docstring-header crlf_doc 2:3=f
skylint function-docstring-header docstring_esc 2:3=f
skylint function-docstring-header syntax_scan_0 75:5=go_environment_vars 125:5=_emit_go_asm_action
skylint function-docstring-return syntax_scan_0 275:5=go_library_impl 534:5=go_test_impl
skylint load load_dup_mod_diff 2:16=x
skylint load load_rebind 1:17=x
skylint load load_twice_same 2:17=b
skylint load load_unused 1:17=b
skylint load load_unused_part 1:22=c
skylint load resolve_resolve_41 1:17=x 3:17=x
skylint load resolve_resolve_42 2:17=x 4:17=x
skylint load resolve_resolve_43 2:17=x 4:17=x
skylint load resolve_resolve_44 2:17=x 4:17=x
skylint load starlark_assign_37 2:22=assert 4:22=assert
skylint load starlark_assign_38 2:22=assert 4:22=assert
skylint load starlark_dict_4 3:32=freeze
skylint load starlark_misc_5 3:22=assert 3:32=matches
skylint load starlark_misc_6 2:22=len
skylint load starlark_misc_8 1:22=froze
skylint load syntax_errors_31 1:12=x
skylint load syntax_errors_35 2:12=x 3:12=x 3:16=y2 4:11=x2 4:20=y
skylint load syntax_errors_40 2:17=x
skylint load syntax_scan_0 17:40=go_repositories 18:41=go_repository 18:58=new_go_repository 19:37=go_prefix
skylint name-conventions starlark_math_0 265:1=oneDeg 275:1=oneRad 295:1=asinhOne 307:1=atanhHalf 321:1=coshOne 331:1=sinhOne 343:1=tanhOne
skylint name-conventions starlark_time_0 69:1=refTime 70:1=tenHoursAfterRefTime 134:1=oneSecondAfterRefTime 135:1=oneYearAfterRefTime 136:1=oneYearBeforeRefTime 137:1=twoYearsBeforeRefTime 138:1=tenHoursBeforeRefTime
skylint no-effect no_effect 2:5 3:5 4:5
skylint no-effect syntax_errors_45 2:1
skylint no-effect syntax_scan_0 22:1 1069:1 1135:1
skylint redefined-variable aug_top 2:1=x
skylint redefined-variable rebind 2:1=x
skylint redefined-variable redefined 2:1=x
skylint redefined-variable resolve_resolve_11 11:1=y
skylint redefined-variable resolve_resolve_3 3:1=x
skylint redefined-variable resolve_resolve_35 4:1=x
skylint redefined-variable resolve_resolve_36 6:1=M 10:1=U
skylint redefined-variable resolve_resolve_4 8:1=M 12:1=U
skylint uninitialized resolve_resolve_10 6:6=i
skylint uninitialized resolve_resolve_12 6:5=b 8:5=d
skylint uninitialized resolve_resolve_13 5:5=x
skylint uninitialized resolve_resolve_7 4:6=x
skylint uninitialized starlark_assign_26 10:9=x
skylint uninitialized starlark_function_8 6:13=x 17:12=x
skylint uninitialized resolve_resolve_11 8:4=x
skylint uninitialized starlark_assign_27 5:4=x
skylint uninitialized starlark_list_0 144:5=a_list
skylint unreachable unreachable 3:5
skylint unused-variable call_star 1:13=k
skylint unused-variable for_tuple 2:9=x
skylint unused-variable list_append 4:5=y
skylint unused-variable reserved_names 1:12=nonlocal_
skylint unused-variable resolve_resolve_10 5:4=inner
skylint unused-variable resolve_resolve_11 8:4=x
skylint unused-variable resolve_resolve_38 4:7=car 6:7=can 8:7=capital 10:7=caz
skylint unused-variable resolve_resolve_40 8:7=abc
skylint unused-variable star_args_kwonly 1:8=args
skylint unused-variable star_kwonly 1:7=a 1:16=c
skylint unused-variable starlark_assign_18 6:5=a 6:8=b
skylint unused-variable starlark_assign_27 5:4=x
skylint unused-variable starlark_benchmark_0 10:13=x 18:13=x 22:13=x 39:9=a 45:9=a 52:9=acc 59:9=x 63:13=a 151:5=l
skylint unused-variable starlark_builtins_0 18:1=_1 19:1=_2
skylint unused-variable starlark_dict_4 67:5=some_dict
skylint unused-variable starlark_function_3 8:7=a 8:10=b 8:13=c 8:16=d 8:19=e 8:22=f 8:25=g 8:28=h 9:7=i 9:10=j 9:13=k 9:16=l 9:19=m 9:22=n 9:25=o 9:28=p 10:7=q 10:10=r 10:13=s 10:16=t 10:19=u 10:22=v 10:25=w 10:28=x 11:7=y 11:10=z 11:13=A 11:16=B 11:19=C 11:22=D 11:25=E 11:28=F 12:7=G 12:10=H 12:13=I 12:16=J 12:19=K 12:22=L 12:25=M 12:28=N 13:7=O 13:10=P 13:13=Q 13:16=R 13:19=S 13:22=T 13:25=U 13:28=V 14:7=W 14:10=X 14:13=Y 14:16=Z 14:19=aa 14:23=bb 14:27=cc 14:31=dd 15:7=ee 15:11=ff 15:15=gg 15:19=hh 15:23=ii 15:27=jj 15:31=kk 15:35=ll 16:7=mm
skylint unused-variable starlark_function_8 4:5=x 13:5=inner
skylint unused-variable starlark_function_9 5:7=x 6:7=x 6:10=y 7:7=x 7:10=y 7:19=args 8:7=x 8:10=y 8:19=args 8:25=z 9:7=x 9:10=y 9:19=args 9:25=z 9:35=kwargs
skylint unused-variable starlark_function_param_0 3:18=a 3:21=b 3:24=c 4:13=a 4:20=b 4:28=c 5:22=a 5:25=b 5:28=c 5:35=d 6:18=a 6:21=b 6:29=args 7:25=a 7:28=b 7:36=args 7:42=c 7:49=d 8:17=a 8:20=b 8:30=c 8:37=d 9:17=a 9:20=b 9:27=c 9:36=kwargs 10:32=a 10:35=b 10:43=args 10:49=c 10:56=d 10:59=e 10:68=kwargs
skylint unused-variable starlark_list_0 144:5=a_list 150:5=x 257:9=x 264:9=x
skylint unused-variable starlark_set_0 129:5=s 135:5=s 141:5=s
skylint unused-variable starlark_string_0 409:9=x
skylint unused-variable syntax_errors_2 3:7=a 4:8=args 5:9=kwargs
skylint unused-variable unused_var 2:5=x
`
