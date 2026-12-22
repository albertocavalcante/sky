package buildtools

import (
	"reflect"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// everyNode has every type of node that the parser makes.
const everyNode = `# before
load(":a.bzl", "a", b = "c")  # suffix

# block

x = f(a.b[1], ["l"]) + [i for i in {"k": 2} if i][1:2:3]
y: int = {1, (2), not 3} if x else (4, 5)
type T[A] = B[A, ...]

def f[C](p, q: list[int] = 1, *args, **kw) -> int:
    for i in p:
        if i:
            break
        else:
            pass
    return lambda z: z

# after
`

// TestSameFileSeesEveryField changes every field of every node, one at a time.
// It fails if a new version of buildtools adds a field that sameFile leaves out.
func TestSameFileSeesEveryField(t *testing.T) {
	parse := func() *build.File {
		f, err := parseAs(build.TypeBzl, "defs.bzl", []byte(everyNode))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a, b := parse(), parse()
	if !sameFile(a, b) {
		t.Fatal("two parses of one source differ")
	}

	seen := make(map[reflect.Type]bool)
	changes := 0
	// try sets v to other and checks that this shows.
	try := func(path string, v, other reflect.Value) {
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		v.Set(other)
		if sameFile(a, b) {
			t.Errorf("a change of %s is not seen", path)
		}
		v.Set(old)
		changes++
	}
	comment := reflect.ValueOf(build.Comment{Token: "# new"})
	ident := reflect.ValueOf(&build.Ident{Name: "new"})
	var visit func(path string, v reflect.Value)
	visit = func(path string, v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				visit(path+"."+v.Type().Field(i).Name, v.Field(i))
			}
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				if ident.Type().AssignableTo(v.Type()) {
					try(path, v, ident)
				}
				return
			}
			try(path, v, reflect.Zero(v.Type()))
			node := v.Elem()
			if v.Kind() == reflect.Interface {
				node = node.Elem()
			}
			seen[node.Type()] = true
			visit(node.Type().Name(), node)
		case reflect.Slice:
			for i := range v.Len() {
				visit(path+"[]", v.Index(i))
			}
			longer := reflect.MakeSlice(v.Type(), v.Len()+1, v.Len()+1)
			reflect.Copy(longer, v)
			if last := longer.Index(v.Len()); comment.Type().AssignableTo(last.Type()) {
				last.Set(comment)
			}
			try(path, v, longer)
		case reflect.Int:
			try(path, v, reflect.ValueOf(int(v.Int())+1).Convert(v.Type()))
		case reflect.Bool:
			try(path, v, reflect.ValueOf(!v.Bool()))
		case reflect.String:
			try(path, v, reflect.ValueOf(v.String()+"x"))
		default:
			t.Fatalf("%s has kind %s", path, v.Kind())
		}
	}
	visit("File", reflect.ValueOf(a).Elem())
	if !sameFile(a, b) {
		t.Fatal("the test did not restore the tree")
	}
	if changes < 500 {
		t.Errorf("only %d changes", changes)
	}
	for _, node := range []build.Expr{
		&build.CommentBlock{}, &build.Ident{}, &build.TypedIdent{}, &build.BranchStmt{}, &build.LiteralExpr{},
		&build.StringExpr{}, &build.CallExpr{}, &build.DotExpr{}, &build.Comprehension{}, &build.ForClause{},
		&build.IfClause{}, &build.KeyValueExpr{}, &build.DictExpr{}, &build.ListExpr{}, &build.SetExpr{},
		&build.TupleExpr{}, &build.UnaryExpr{}, &build.BinaryExpr{}, &build.AssignExpr{}, &build.ParenExpr{},
		&build.SliceExpr{}, &build.IndexExpr{}, &build.LambdaExpr{}, &build.ConditionalExpr{}, &build.LoadStmt{},
		&build.DefStmt{}, &build.ReturnStmt{}, &build.ForStmt{}, &build.IfStmt{}, &build.End{},
		&build.TypeAppExpr{}, &build.EllipsisExpr{}, &build.TypeAliasStmt{},
	} {
		if !seen[reflect.TypeOf(node).Elem()] {
			t.Errorf("everyNode has no %T", node)
		}
	}
}
