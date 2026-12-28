package skycheck

import (
	"slices"
	"strings"
	"testing"
)

// boringsslStyleLucicfg models boringssl/infra/config/main.star inside a Bazel
// repository: it starts with #!/usr/bin/env lucicfg and uses LUCI globals.
const boringsslStyleLucicfg = `#!/usr/bin/env lucicfg

lucicfg.check_version("1.30.9")
lucicfg.enable_experiment("crbug.com/1182002")
lucicfg.config(lint_checks = ["default"])

luci.project(
    name = "boringssl",
    buildbucket = "cr-buildbucket.appspot.com",
    swarming = "chromium-swarm.appspot.com",
    acls = [
        acl.entry(
            roles = [acl.BUILDBUCKET_READER, acl.CQ_COMMITTER],
            groups = "all",
        ),
    ],
)

luci.bucket(name = "ci")

luci.builder(
    name = "linux",
    bucket = "ci",
    execution_timeout = 45 * time.minute,
    dimensions = {"os": "Ubuntu"},
    properties = {
        "extra": json.encode(struct(os = "linux")),
        "note": io.read_file("note.txt"),
    },
)

luci.cq(status_host = "chromium-cq-status.appspot.com")

luci.cq_tryjob_verifier(
    builder = "linux",
    mode_allowlist = [cq.MODE_DRY_RUN],
)

_dims = swarming.dimension
_proto = proto.new_descriptor_set
`

func TestRun_LucicfgShebang(t *testing.T) {
	t.Run("boringssl-style main.star in Bazel repo is clean", func(t *testing.T) {
		files := map[string]string{
			"MODULE.bazel":           "module(name = \"boringssl\", version = \"0.1.0\")\n",
			"BUILD.bazel":            "cc_library(name = \"crypto\", srcs = [\"a.c\"])\n",
			"infra/config/main.star": boringsslStyleLucicfg,
		}
		code, got := runJSON(t, files)
		if code != exitOK || len(got) != 0 {
			t.Errorf("exit code = %d, diagnostics = %v; want 0 and none", code, got)
		}
	})

	t.Run("shebang variants are recognized", func(t *testing.T) {
		const body = "\nlucicfg.config()\nluci.project(name = \"p\", acls = [acl.entry()])\n"
		files := map[string]string{
			"direct.star":       "#!/usr/bin/lucicfg" + body,
			"env_split.star":    "#!/usr/bin/env -S lucicfg generate" + body,
			"env_space.star":    "#! /usr/bin/env lucicfg" + body,
			"bom_crlf.star":     "\xef\xbb\xbf#!/usr/bin/env lucicfg\r\nlucicfg.config()\r\n",
			"extensionless_run": "#!/usr/bin/env lucicfg" + body,
		}
		// Only .star files are discovered by directory walk; check them first.
		code, got := runJSON(t, map[string]string{
			"direct.star":    files["direct.star"],
			"env_split.star": files["env_split.star"],
			"env_space.star": files["env_space.star"],
			"bom_crlf.star":  files["bom_crlf.star"],
		})
		if code != exitOK || len(got) != 0 {
			t.Errorf("variants: exit code = %d, diagnostics = %v; want 0 and none", code, got)
		}
	})

	t.Run("real errors and warnings in lucicfg files are still reported", func(t *testing.T) {
		files := map[string]string{
			"unused.star": "#!/usr/bin/env lucicfg\ndef f():\n    is_static = True\n    return luci.bucket(name = \"ci\")\n",
			"syntax.star": "#!/usr/bin/env lucicfg\ndef broken(:\n",
			"typo.star":   "#!/usr/bin/env lucicfg\nlucicgf.config()\n",
		}
		code, got := runJSON(t, files)
		want := []string{
			"syntax.star:2:parse-error",
			"typo.star:2:unknown-name",
			"unused.star:3:unused",
		}
		if code != exitError || !slices.Equal(findingStrings(got), want) {
			t.Errorf("exit code = %d, diagnostics = %v; want %d and %v", code, findingStrings(got), exitError, want)
		}
	})

	t.Run("plain star and unknown shebangs still report undefined errors", func(t *testing.T) {
		files := map[string]string{
			// Co-locate a lucicfg file in the same run to verify checker cache isolation.
			"infra/config/main.star": boringsslStyleLucicfg,
			"plain.star":             "lucicfg.config()\nx = missing_var\n",
			"unknown_shebang.star":   "#!/usr/bin/env starlark\nlucicfg.config()\n",
			"other_tool.star":        "#!/usr/bin/env mytool\nx = unknown_global\n",
			"comment_shebang.star":   "# #!/usr/bin/env lucicfg\nlucicfg.config()\n",
			".drone.star":            "def main(ctx):\n    return [{\"name\": ctx.repo.name}]\n",
		}
		code, got := runJSON(t, files)
		want := []string{
			"comment_shebang.star:2:undefined",
			"other_tool.star:2:undefined",
			"plain.star:1:undefined",
			"plain.star:2:undefined",
			"unknown_shebang.star:2:undefined",
		}
		if code != exitError || !slices.Equal(findingStrings(got), want) {
			t.Errorf("exit code = %d, diagnostics = %v; want %d and %v", code, findingStrings(got), exitError, want)
		}
	})

	t.Run("drone.star still catches undefined names", func(t *testing.T) {
		code, got := runJSON(t, map[string]string{
			".drone.star": "def main(ctx):\n    return [missing_step(ctx)]\n",
		})
		want := []string{".drone.star:2:undefined"}
		if code != exitError || !slices.Equal(findingStrings(got), want) {
			t.Errorf("exit code = %d, diagnostics = %v; want %d and %v", code, findingStrings(got), exitError, want)
		}
	})

	t.Run("explicit --dialect=starlark overrides lucicfg shebang", func(t *testing.T) {
		code, got := runJSON(t, map[string]string{
			"main.star": "#!/usr/bin/env lucicfg\nlucicfg.config()\n",
		}, "--dialect=starlark")
		want := []string{"main.star:2:undefined"}
		if code != exitError || !slices.Equal(findingStrings(got), want) {
			t.Errorf("exit code = %d, diagnostics = %v; want %d and %v", code, findingStrings(got), exitError, want)
		}
	})

	t.Run("typo in lucicfg suggests lucicfg builtin", func(t *testing.T) {
		got := strings.Join(checkTree(t, map[string]string{
			"main.star": "#!/usr/bin/env lucicfg\nlucicgf.config()\n",
		}), "\n")
		if !strings.Contains(got, "warning unknown-name undefined: lucicgf (did you mean lucicfg?)") {
			t.Errorf("got %q, want lucicfg typo suggestion", got)
		}
	})
}
