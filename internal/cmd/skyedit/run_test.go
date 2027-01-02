package skyedit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const build = `java_library(
    name = "app",
    deps = [":core"] + select({
        ":linux": [":optional", ":both"],
        "//conditions:default": [":both"],
    }),
)
java_library(name = "other", deps = [":both"])
`

const branch = "remove deps --target //:app --label :both --branch :linux"

func workspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for path, content := range map[string]string{"MODULE.bazel": "", "BUILD.bazel": build} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func invoke(t *testing.T, dir, command, src string, exit int) (string, string) {
	t.Helper()
	args := append(strings.Fields(command), "--workspace", dir)
	var out, diag bytes.Buffer
	if got := Run(args, strings.NewReader(src), &out, &diag); got != exit {
		t.Fatalf("%s = %d, want %d: %s %s", command, got, exit, out.String(), diag.String())
	}
	data, err := os.ReadFile(filepath.Join(dir, "BUILD.bazel"))
	if err != nil || string(data) != build {
		t.Fatalf("disk changed: %q, %v", data, err)
	}
	return out.String(), diag.String()
}

func TestPreview(t *testing.T) {
	dir := workspace(t)
	diff, diag := invoke(t, dir, branch, "", 0)
	const expected = `--- a/BUILD.bazel
+++ b/BUILD.bazel
@@ -1,7 +1,7 @@
 java_library(
     name = "app",
     deps = [":core"] + select({
-        ":linux": [":optional", ":both"],
+        ":linux": [":optional"],
         "//conditions:default": [":both"],
     }),
 )
`
	if diff != expected || diag != "" {
		t.Fatalf("diff %q, stderr %q", diff, diag)
	}
	a, diag := invoke(t, dir, branch+" --output=json --check", "", 2)
	b, errout := invoke(t, dir, branch+" --stdin --output json --check", build, 2)
	if a != b || diag != "" || errout != "" {
		t.Fatalf("disk and stdin differ: %q %q %q %q", a, b, diag, errout)
	}
	var r result
	if err := json.Unmarshal([]byte(a), &r); err != nil {
		t.Fatal(err)
	}
	if r.Schema != "sky.edit.result.v1" || r.Operation != "remove" || r.Scope != "bazel" || r.Status != "change" || r.Reason != "would_change" || r.Exit != 2 || r.Path == nil || *r.Path != "BUILD.bazel" || len(r.Edits) != 1 || r.Edits[0] != (edit{Start: 94, End: 103}) || r.Before == nil || *r.Before != "99de78965987c6b1613acde40111f645c102bdf7c8183d2cbdc94bbe4a11c76a" || r.After == nil || *r.After != "ca6c7479de6961b402a37a432ab5203e8cbdaf44db4943ce43c722a0e6ab921b" {
		t.Fatal(a)
	}
	if len(r.Locations) != 1 || r.Locations[0].Line != 4 || r.Locations[0].Column != 33 || r.Locations[0].Branch == nil || *r.Locations[0].Branch != ":linux" {
		t.Fatal(a)
	}
}

func TestOutcomes(t *testing.T) {
	dir := workspace(t)
	const direct = "remove deps --target //:app --label :both --direct"
	for _, tt := range []struct {
		command, src, reason string
		exit                 int
	}{
		{direct, build, "already_absent", 0},
		{direct + " --require-match", build, "unmatched", 3},
		{branch, strings.Replace(build, ":linux", ":else", 1), "unmatched", 3},
		{branch, strings.Replace(build, ":optional", ":both", 1), "ambiguous", 3},
		{branch, "# keep\n" + build, "protected", 3},
		{branch, "bad(", "invalid_source", 1},
		{direct, `java_library(name="app", deps=[":both"])`, "would_change", 0},
	} {
		out, diag := invoke(t, dir, tt.command+" --stdin --output=json", tt.src, tt.exit)
		var r result
		if err := json.Unmarshal([]byte(out), &r); err != nil || diag != "" || r.Exit != tt.exit || r.Reason != tt.reason || r.Edits == nil || r.Locations == nil {
			t.Errorf("wanted %s, got %s %s %v", tt.reason, out, diag, err)
		}
		if tt.reason != "would_change" && len(r.Edits) != 0 || tt.exit != 0 && r.After != nil {
			t.Error(out)
		}
	}
	out, diag := invoke(t, dir, direct+" --stdin", "# \x1b[2J\n\njava_library(name=\"app\", deps=[\":both\"])", 1)
	if out != "" || !strings.Contains(diag, "--output=json") {
		t.Errorf("%q %q", out, diag)
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, command := range []string{"", "remove deps", "remove deps --target //:a --label :b", branch + " --direct", branch + " --label :dup", branch + " --write", branch + " --output text", branch + " --check=false", strings.Replace(branch, "//:app", "//../:app", 1)} {
		var out, diag bytes.Buffer
		if code := Run(strings.Fields(command), strings.NewReader(""), &out, &diag); code != 1 || out.Len() != 0 || diag.Len() == 0 {
			t.Errorf("%q: %d, %q, %q", command, code, out.String(), diag.String())
		}
	}
}
