package skytest

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_ExplicitTimeoutZeroOverridesConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := writeStarFile(t, dir, "sky.toml", `[test]
timeout = "20ms"
`)
	file := writeStarFile(t, dir, "test_slowish.star", `def test_slowish():
    x = 0
    for i in range(5000000):
        x = x + 1
    assert.eq(x, 5000000)
`)

	mustFailSkytest(t, "--config", cfgPath, file)
	mustPassSkytest(t, "--config", cfgPath, "--timeout=0", file)
}

func TestConfigFalseFlagsOverrideAndInvalidParallel(t *testing.T) {
	dir := t.TempDir()
	config := writeStarFile(t, dir, "sky.toml", `[test]
fail_fast = true
verbose = true

[test.coverage]
enabled = true
`)
	file := writeStarFile(t, dir, "a_test.star", `def test_a():
    fail("x")

def test_b():
    pass
`)

	stdout, stderr := mustExitSkytest(
		t,
		exitFailed,
		"-config", config,
		"-bail=false",
		"-v=false",
		"-coverage=false",
		file,
	)

	requireOutputContains(t, "stdout", stdout, "test_b")
	requireOutputNotContains(t, "stderr", stderr, "coverage unavailable")

	for _, value := range []string{"0", "-2", "bad", ""} {
		_, errOut := mustExitSkytest(t, exitError, "-config", config, "-j="+value, file)

		requireOutputContains(t, "stderr", errOut, "invalid -j")
	}
}

func TestBailAliasesUseLastFlag(t *testing.T) {
	dir := t.TempDir()
	config := writeStarFile(t, dir, "sky.toml", `[test]
fail_fast = true
`)
	file := writeStarFile(t, dir, "x_test.star", `def test_a():
    fail("x")

def test_b():
    pass
`)

	tests := []struct {
		args  []string
		wantB bool
	}{
		{args: []string{"-bail=true", "-x=false"}, wantB: true},
		{args: []string{"-x=false", "-bail=true"}, wantB: false},
	}

	for _, tc := range tests {
		args := append([]string{"-config", config}, tc.args...)
		args = append(args, file)

		stdout, _ := mustExitSkytest(t, exitFailed, args...)

		if got := strings.Contains(stdout, "test_b"); got != tc.wantB {
			t.Errorf("%v: contains test_b = %t, want %t\nstdout:\n%s", tc.args, got, tc.wantB, stdout)
		}
	}
}

func TestConfigPreludeRelativeToConfigFile(t *testing.T) {
	root := writeTree(t, map[string]string{
		"sky.toml": `[test]
prelude = ["helpers.star"]
`,
		"helpers.star":   "ROOT_VALUE = 1\n",
		"tests/cli.star": "CLI_VALUE = 2\n",
		"tests/a_test.star": `def test_values():
    assert.eq(ROOT_VALUE + CLI_VALUE, 3)
`,
	})
	t.Chdir(filepath.Join(root, "tests"))

	tests := []struct {
		name string
		env  string
		args []string
	}{
		{
			name: "discovered",
			env:  "",
			args: []string{"--prelude=cli.star", "a_test.star"},
		},
		{
			name: "explicit",
			env:  "",
			args: []string{"--config=../sky.toml", "--prelude=cli.star", "a_test.star"},
		},
		{
			name: "environment",
			env:  "../sky.toml",
			args: []string{"--prelude=cli.star", "a_test.star"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", tc.env)

			stdout, _ := mustPassSkytest(t, tc.args...)

			requireOutputContains(t, "stdout", stdout, "1 passed")
		})
	}
}
