package skylint

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const bom = "\ufeff"

// lintBoth runs skylint on src with and without a byte order mark, in the
// same directory, and returns both outputs and exit codes.
func lintBoth(t *testing.T, name, src string, flags ...string) (plain, marked string, plainCode, markedCode int) {
	t.Helper()
	t.Chdir(t.TempDir())
	run := func(content string) (string, int) {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append(flags, name), nil, &out, &stderr)
		return out.String() + stderr.String(), code
	}
	plain, plainCode = run(src)
	marked, markedCode = run(bom + src)
	return plain, marked, plainCode, markedCode
}

func TestBOMFindings(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"BUILD", "load(\"//a:b.bzl\", \"x\")\n", "BUILD:1:21:"}, // the mark is a character of line 1
		{"a.bzl", "\"\"\"D.\"\"\"\n\nX = PACKAGE_NAME\n", "a.bzl:3:5:"},
		{"a.bzl", "def _f():\n    return PACKAGE_NAME\n", "a.bzl:2:12:"},
		{"a.bzl", "X = PACKAGE_NAME  # skylint: disable=all\n", ""},
		{"a.bzl", "# skylint: disable=package-name\nX = PACKAGE_NAME\n", ""},
		{"a.bzl", "# buildifier: disable=package-name\nX = PACKAGE_NAME\n", ""},
	} {
		plain, marked, plainCode, code := lintBoth(t, tc.name, tc.src, "--format=compact", "--disable=module-docstring")
		if code != plainCode {
			t.Errorf("%q: exit %d with a BOM, %d without\n%s", tc.src, code, plainCode, marked)
		}
		if strings.Count(marked, "\n") != strings.Count(plain, "\n") || !strings.Contains(marked, tc.want) {
			t.Errorf("%q: output with a BOM\n%s\nwithout\n%s\nwant %q", tc.src, marked, plain, tc.want)
		}
	}
}

func TestBOMParseErrorPosition(t *testing.T) {
	_, marked, _, code := lintBoth(t, "a.bzl", "x = = 1\n")
	if code != exitError || !strings.Contains(marked, "a.bzl:1:7:") {
		t.Errorf("exit %d, output %s", code, marked)
	}
}

func TestBOMFixKeepsMark(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"a.bzl", "INFO = CcInfo\n"}, // the fix inserts a load at the start
		{"a.bzl", "INFO = CcInfo\n\nJAVA = JavaInfo\n"},
		{"a.bzl", "X = PACKAGE_NAME\n"},
		{"a.bzl", "\"\"\"é.\"\"\"\r\n\r\nX = PACKAGE_NAME\r\n"},
		{"BUILD", "load(\"//a:b.bzl\", \"x\")\n"},
		{"BUILD", "filegroup(name = \"x\")\n\npackage()\n"},
	} {
		_, _, plainCode, code := lintBoth(t, tc.name, tc.src, "--fix")
		if code != plainCode {
			t.Errorf("%q: exit %d with a BOM, %d without", tc.src, code, plainCode)
		}
		got, err := os.ReadFile(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tc.name, []byte(tc.src), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		RunWithIO(context.Background(), []string{"--fix", tc.name}, nil, &out, &stderr)
		want, err := os.ReadFile(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if string(want) == tc.src {
			t.Errorf("%q: nothing to fix", tc.src)
		}
		if string(got) != bom+string(want) {
			t.Errorf("%q: fixed to %q, want the mark and %q", tc.src, got, want)
		}
	}
}

func TestBOMDiff(t *testing.T) {
	plain, marked, _, _ := lintBoth(t, "a.bzl", "\"\"\"D.\"\"\"\n\nX = PACKAGE_NAME\n", "--fix", "--diff")
	if !strings.Contains(marked, "+X = native.package_name()") || strings.ReplaceAll(marked, bom, "") != plain {
		t.Errorf("diff with a BOM:\n%s\nwithout:\n%s", marked, plain)
	}
}

func TestBOMStructuredOutput(t *testing.T) {
	const src = "X = PACKAGE_NAME\n"
	_, marked, _, _ := lintBoth(t, "a.bzl", src, "--format=json", "--disable=all", "--enable=package-name")
	if !strings.Contains(marked, `"column": 6`) {
		t.Errorf("json: %s", marked)
	}

	path := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(path, []byte(bom+src), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + filepath.Dir(path), "--disable=all", "--enable=package-name", path}, nil, &out, &stderr)
	type region struct{ StartLine, StartColumn, EndColumn int }
	var report struct {
		Runs []struct {
			Results []struct {
				Locations []struct {
					PhysicalLocation struct{ Region region }
				}
				Fixes []struct {
					ArtifactChanges []struct {
						Replacements []struct {
							DeletedRegion   region
							InsertedContent struct{ Text string }
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Runs) != 1 || len(report.Runs[0].Results) != 1 {
		t.Fatalf("err=%v stderr=%s\n%s", err, stderr.String(), out.String())
	}
	result := report.Runs[0].Results[0]
	if got := result.Locations[0].PhysicalLocation.Region; got.StartColumn != 6 || got.EndColumn != 18 {
		t.Errorf("region = %+v", got)
	}
	if len(result.Fixes) != 1 {
		t.Fatalf("no fix in %s", out.String())
	}
	t.Logf("fix = %+v", result.Fixes[0])
	r := result.Fixes[0].ArtifactChanges[0].Replacements[0]
	line := []rune(bom + strings.TrimSuffix(src, "\n"))
	if got := string(line[:r.DeletedRegion.StartColumn-1]) + r.InsertedContent.Text + string(line[r.DeletedRegion.EndColumn-1:]); strings.TrimSuffix(got, "\n") != bom+"X = native.package_name()" {
		t.Errorf("applied fix = %q (%+v)", got, r)
	}
}
