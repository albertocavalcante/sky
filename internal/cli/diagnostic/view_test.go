package diagnostic

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rivo/uniseg"
)

func TestSnapshotAndLabels(t *testing.T) {
	data := []byte("options = {\r    \"a\": 1,\r\n    \"a\": 2,\n}")
	d := Finding{Path: "BUILD", Code: "duplicate-dict-key", Severity: "error", Message: "Duplicate key", Primary: Span{3, 5, 3, 8}, Related: Span{2, 5, 2, 8}, Label: "first key"}
	src := Capture(data, []Finding{d}, true)
	clear(data)
	got := (View{Width: 80}).Render(d, src)
	want := "error[duplicate-dict-key]  Duplicate key\n  --> BUILD:3:5\n2 |     \"a\": 1,\n  |     --- first key\n3 |     \"a\": 2,\n  |     ^^^\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if len(src) != 2 {
		t.Fatalf("captured %v", src)
	}
}

func TestColumnsAndCropping(t *testing.T) {
	for _, prefix := range []string{"\t界👩‍💻e\u0301 ", "a\x1b[31m", strings.Repeat("界", 90) + " ", strings.Repeat("x", 39)} {
		line := prefix + "bad" + strings.Repeat("!", 90)
		start := len([]rune(prefix)) + 1
		d := Finding{Path: "a", Severity: "warning", Code: "unused", Message: "Unused", Primary: Span{1, start, 1, start + 3}}
		for _, width := range []int{48, 80, 120} {
			got := (View{Width: width}).Render(d, Source{1: line})
			lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
			for _, s := range lines {
				if uniseg.StringWidth(s) > width || strings.ContainsAny(s, "\t\x1b") {
					t.Fatalf("width %d: %q", width, s)
				}
			}
			if len(lines) != 4 || !strings.Contains(lines[2], "bad") ||
				uniseg.StringWidth(strings.Split(lines[2], "bad")[0]) != strings.Index(lines[3], "^^^") {
				t.Fatalf("misaligned:\n%s", got)
			}
		}
	}
}

func TestFallbackAndColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var out bytes.Buffer
	v := New(&out, "auto", true)
	d := Finding{Path: "bad\npath\x1b", Severity: "warning", Code: "unused", Message: "a\u009bb\r\nc", Primary: Span{4, 3, 4, 99}, Help: "a hint"}
	plain := v.Render(d, Source{4: "x"})
	if strings.ContainsAny(plain, "\x1b\r\u009b") || strings.Contains(plain, " | ") || !strings.Contains(plain, "warning[unused]") || !strings.Contains(plain, "help") {
		t.Fatalf("fallback: %q", plain)
	}
	if got := New(&out, "always", false).Render(d, nil); !strings.Contains(got, "\x1b[33m") || !strings.Contains(got, "\x1b[0m") {
		t.Fatalf("color: %q", got)
	}
	if got := New(&out, "never", false).Render(d, nil); got != plain {
		t.Fatalf("plain: %q", got)
	}
}

func TestLongWordsAndPaths(t *testing.T) {
	d := Finding{Path: strings.Repeat("a/", 45) + "界.star", Primary: Span{8, 7, 8, 9}, Severity: "error", Code: "undefined", Message: strings.Repeat("👩‍💻", 85), Help: strings.Repeat("p", 200)}
	got := (View{Width: 48}).Render(d, nil)
	if !strings.Contains(got, "界.star:8:7") || strings.Count(got, "👩‍💻") != 85 || strings.Count(got, "p") < 200 {
		t.Fatal(got)
	}
	for _, line := range strings.Split(got, "\n") {
		if uniseg.StringWidth(line) > 48 {
			t.Errorf("overlong: %q", line)
		}
	}
}

func TestSafeLinks(t *testing.T) {
	v := View{Links: true, Width: 80}
	if filepath.Separator == '/' {
		got := v.location(Finding{Path: "file #1.star"})
		if !strings.Contains(got, "\x1b]8;;file:///") || !strings.HasSuffix(got, "/file%20%231.star\x1b\\file #1.star\x1b]8;;\x1b\\") {
			t.Errorf("expected visible path and encoded link: %q", got)
		}
	}
	for _, path := range []string{"../file.star", "file\nname", "a\x1b[2J", "./no.star", "/tmp/a.star"} {
		if got := v.location(Finding{Path: path}); strings.ContainsAny(got, "\x1b\n") {
			t.Errorf("unsafe link: %q", got)
		}
	}
}

func TestColorPrecedence(t *testing.T) {
	var out bytes.Buffer
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	opts := Options{Color: "auto"}
	if !opts.View(&out).Color {
		t.Fatal("FORCE_COLOR ignored")
	}
	t.Setenv("NO_COLOR", "1")
	if opts.View(&out).Color {
		t.Fatal("NO_COLOR ignored")
	}
	opts.Color = "always"
	if !opts.View(&out).Color {
		t.Fatal("explicit color ignored")
	}
	opts.NoColor = true
	if opts.View(&out).Color {
		t.Fatal("--no-color ignored")
	}
}
