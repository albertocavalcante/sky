package inspect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCompareConfigurations(t *testing.T) {
	for _, right := range []string{"formal", "casual", "fail"} {
		t.Run(right, func(t *testing.T) {
			const owner = "root//:hello (<unspecified>)"
			o := options{host: "buck2", binary: "/test/buck2", workspace: "/test", label: "//:hello", isolation: "demo", left: []string{"demo.style=default", "demo.style=casual"}, right: []string{"demo.style=" + right}}
			var calls [][]string
			result, err := compare(t.Context(), o, func(_ context.Context, args ...string) ([]byte, error) {
				calls = append(calls, args)
				if slices.Equal(args, []string{"--version"}) {
					return []byte("test version\n"), nil
				}
				if args[0] != "--isolation-dir=demo" || args[2] != "//:hello" {
					t.Fatalf("unexpected args: %q", args)
				}
				style := strings.TrimPrefix(args[len(args)-1], "demo.style=")
				if style == "fail" {
					return nil, errors.New("analysis failed")
				}
				if args[1] == "cquery" {
					return fmt.Appendf(nil, `{%q:{"buck.providers":{"Style":%q}}}`, owner, style), nil
				}
				if args[1] != "aquery" {
					t.Fatalf("unexpected command: %q", args)
				}
				key := "(target: \x60" + owner + "\x60, id: \x600\x60)"
				return fmt.Appendf(nil, `{%q:{"kind":"write","identifier":"message","contents":%q}}`, key, style), nil
			})
			if right == "fail" {
				if err == nil || !strings.Contains(err.Error(), "right configuration: cquery") || !reflect.DeepEqual(result, report{}) {
					t.Fatalf("failure: %#v %v", result, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != 5 || result.Left.ProviderTarget != owner || result.Right.ProviderTarget != owner || result.Version != "test version" {
				t.Fatalf("observations: %+v", result)
			}
			for _, args := range calls[1:3] {
				if !slices.Equal(args[len(args)-4:], []string{"-c", "demo.style=default", "-c", "demo.style=casual"}) {
					t.Fatalf("order lost: %q", args)
				}
			}
			if right == "formal" {
				if !slices.Equal(result.Providers, []string{"Style"}) || !slices.Equal(result.Writes, []string{"message"}) {
					t.Fatalf("missed difference: %+v", result)
				}
			} else if len(result.Providers)+len(result.Writes) != 0 {
				t.Fatal(result)
			}
		})
	}
}

func TestCompareRejectsBeforeHost(t *testing.T) {
	for _, label := range []string{"//...", "//:all", "//pkg:all-targets", "//:one //:two", "@args", "-h", "//bl/../a:x", "//:all()", "//:hello\n"} {
		var out bytes.Buffer
		err := Run(t.Context(), []string{"--host=bazel", "--left=x=a", "--right=x=b", "--provider=//:a.bzl%Info", "--", label}, &out, &out)
		if err == nil {
			t.Errorf("accepted %q", label)
		}
	}
	if got := changed(map[string]any{"empty": nil, "same": 1}, map[string]any{"added": nil, "same": 1}); !slices.Equal(got, []string{"added", "empty"}) {
		t.Fatal(got)
	}
}
func TestOutputLimit(t *testing.T) {
	b := limitedBuffer{limit: 3}
	if n, err := b.Write([]byte("123")); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := b.Write([]byte("4")); err == nil || !b.exceeded || b.buf.String() != "123" {
		t.Fatal("accepted oversized output")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (options{binary: "does-not-exist"}).execute(ctx, "arg"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// The host reads the label as a query, where "+" is an operator.
func TestLabelStaysOneQueryWord(t *testing.T) {
	stop := errors.New("stop")
	for label, want := range map[string]string{"//p:a": "//p:a", "//p:sub/a.txt": "//p:sub/a.txt", "//p:a+b": `"//p:a+b"`} {
		for host, o := range map[string]options{
			"bazel": {provider: "//p+q:rules.bzl%Info"},
			"buck2": {isolation: "demo"},
		} {
			o.host, o.label, o.left, o.right = host, label, []string{"a.b=c"}, []string{"a.b=d"}
			var queries []string
			_, err := compare(t.Context(), o, func(_ context.Context, args ...string) ([]byte, error) {
				if slices.Equal(args, []string{"--version"}) {
					return []byte("test version\n"), nil
				}
				i := slices.IndexFunc(args, func(arg string) bool { return arg == "cquery" || arg == "aquery" })
				queries = append(queries, args[i:i+2]...)
				if args[i] == "cquery" {
					return nil, nil
				}
				return nil, stop
			})
			if !errors.Is(err, stop) || !slices.Equal(queries, []string{"cquery", want, "aquery", want}) {
				t.Errorf("%s %s: queries %q, want %s, error %v", host, label, queries, want, err)
			}
		}
	}
}
