package skylint

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/cli/diagnostic"
	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintrules"
	"github.com/albertocavalcante/sky/internal/starlark/linter/sarifreport"
	"github.com/albertocavalcante/sky/internal/starlark/linter/starcheck"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK      = 0
	exitError   = 1
	exitWarning = 2
)

// Run executes skylint with the given arguments.
// Returns exit code.
func Run(args []string) int {
	cli.CollectLessOften()
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		enableFlag         string
		disableFlag        string
		formatFlag         string
		sarifRoot          string
		configFlag         string
		warningsAsErrors   bool
		listRulesFlag      bool
		listCategoriesFlag bool
		explainFlag        string
		versionFlag        bool
		fixFlag            bool
		diffFlag           bool
		excludeFlag        string
		dialectFlag        string
		pluginsFlag        bool
		fixChecksFlag      bool
		loadCache          int64 = linter.DefaultLoadCacheBytes
		testFlag           bool
		baselineFlag       string
		writeBaselineFlag  string
	)

	fs := flag.NewFlagSet("skylint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&enableFlag, "enable", "", "enable comma-separated rules or categories ('all' skips cartesian-expansion)")
	fs.StringVar(&disableFlag, "disable", "", "disable rules (comma-separated, supports patterns like 'native-*')")
	fs.StringVar(&formatFlag, "format", "text", "output format: text, rich, compact, json, github, sarif")
	var richOptions diagnostic.Options
	richOptions.Bind(fs)
	fs.StringVar(&sarifRoot, "sarif-root", ".", "checkout root for SARIF source paths")
	fs.StringVar(&configFlag, "config", "", "JSON config path (default: .skylint.json, otherwise sky.toml/config.sky/sky.star)")
	fs.BoolVar(&warningsAsErrors, "warnings-as-errors", false, "treat warnings as errors")
	fs.BoolVar(&listRulesFlag, "list-rules", false, "list all available rules")
	fs.BoolVar(&listCategoriesFlag, "list-categories", false, "list all rule categories")
	fs.StringVar(&explainFlag, "explain", "", "show detailed explanation for a rule")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.BoolVar(&fixFlag, "fix", false, "automatically fix issues where possible (atomic write: needs a writable directory)")
	fs.BoolVar(&diffFlag, "diff", false, "show diff of fixes without applying (use with --fix)")
	fs.StringVar(&excludeFlag, "exclude", "", "comma-separated directory names to skip during recursive discovery")
	fs.Func("dialect", choice.FlagHelp, func(value string) error {
		dialectFlag = value
		return choice.CheckFlag(value)
	})
	fs.BoolVar(&pluginsFlag, "plugins", true, "run the checks of the project's configuration, which are Starlark code of the project; --plugins=false skips them")
	fs.BoolVar(&fixChecksFlag, "fix-checks", false, "with --fix, also apply the fixes that the project's checks suggest")
	fs.BoolVar(&testFlag, "test", false, "test the project's own rules: compare their findings in the files with '# want namespace/rule' comments")
	fs.StringVar(&baselineFlag, "baseline", "", "report only where there are more findings of a rule in a file than the baseline file has")
	fs.StringVar(&writeBaselineFlag, "write-baseline", "", "record the findings of this run in a baseline file")
	fs.Func("load-cache", loadCacheHelp, func(value string) error {
		var err error
		loadCache, err = parseSize(value)
		return err
	})

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skylint [flags] path ...")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Lints Starlark files.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skylint BUILD.bazel              # Lint a single file")
		cli.Writeln(stderr, "  skylint ./...                    # Lint all files recursively")
		cli.Writeln(stderr, "  skylint --enable=all .           # Include opt-in Buildtools rules")
		cli.Writeln(stderr, "  skylint --disable=native-* .     # Disable native-* rules")
		cli.Writeln(stderr, "  skylint --fix .                  # Fix issues automatically")
		cli.Writeln(stderr, "  skylint --fix --diff .           # Preview fixes as diff")
		cli.Writeln(stderr, "  skylint --list-rules             # List all available rules")
		cli.Writeln(stderr, "  skylint --explain=load           # Explain the 'load' rule")
		cli.Writeln(stderr, "  skylint --format=sarif src/      # Output as SARIF 2.1.0")
		cli.Writeln(stderr, "  skylint --dialect=buck2 .        # Lint .bzl files as Buck2's")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if formatFlag == "rich" {
		stderr = diagnostic.Messages{Out: stderr}
	}
	if err := richOptions.Validate(); err != nil {
		cli.Writef(stderr, "skylint: %v\n", err)
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skylint %s\n", version.String())
		return exitOK
	}

	// Create registry and register all buildtools rules
	registry := linter.NewRegistry()
	if err := registry.Register(lintrules.All(predeclared.Provider{})...); err != nil {
		cli.Writef(stderr, "skylint: failed to register rules: %v\n", err)
		return exitError
	}

	// An explicit JSON config cannot declare project rules. Only discover them
	// for listings and explanations when the project supplies the configuration.
	if configFlag == "" && (listRulesFlag || listCategoriesFlag || explainFlag != "") {
		if err := registerStaticPolicies(registry); err != nil {
			cli.Writef(stderr, "skylint: warning: the rules of the project are not listed: %v\n", err)
		}
	}

	// Handle --list-rules
	if listRulesFlag {
		return listRules(stdout, registry)
	}

	// Handle --list-categories
	if listCategoriesFlag {
		return listCategories(stdout, registry)
	}

	// Handle --explain
	if explainFlag != "" {
		return explainRule(stdout, stderr, registry, explainFlag)
	}

	// Load configuration file
	cwd, err := os.Getwd()
	if err != nil {
		cli.Writef(stderr, "skylint: working directory: %v\n", err)
		return exitError
	}
	config, source, project, err := loadLintConfig(configFlag, cwd)
	if err != nil {
		cli.Writef(stderr, "skylint: failed to load config: %v\n", err)
		return exitError
	}
	configSource := source.Path
	var table skyconfig.DialectConfig
	tablePath := configSource
	doubt := "" // why the table of the project may be another one, or ""
	if project != nil {
		table = project.Dialect
	} else if source.JSON && (dialectFlag == "" || choice.NeedsTable(dialectFlag)) {
		// The dialects describe the files, not the rules, so they also apply when
		// a JSON file selects the rules.
		// Only sky.toml counts then: a fix for the wrong dialect would damage
		// files, so one that is not valid is an error, but no code runs.
		found, err := choice.FindProject(cwd)
		if err != nil {
			cli.Writef(stderr, "skylint: failed to load config: %v\n", err)
			return exitError
		}
		// That stops skylint only when the file would select the rules.
		if found.Unread != nil {
			cli.Writef(stderr, "skylint: warning: %v; its dialects are not used\n", found.Unread)
		}
		if found.Ignored != "" {
			cli.Writef(stderr, "skylint: note: a JSON file selects the lint rules, so %s is not run and its dialects are not used (use --dialect, or replace it by a sky.toml)\n", found.Ignored)
		}
		table, tablePath = found.Table, found.Path
		if found.Unread != nil {
			doubt = "the config that SKY_CONFIG names may say that these files are not Bazel's; use --dialect, or correct SKY_CONFIG"
		} else if found.Ignored != "" && found.Path == "" {
			doubt = found.Ignored + " may say that these files are not Bazel's; use --dialect, or replace it by a sky.toml"
		}
	}
	dialects, err := choice.New(dialectFlag, table, tablePath, choice.NewMarkers())
	if err != nil {
		cli.Writef(stderr, "skylint: %v\n", err)
		return exitError
	}

	if doubt != "" {
		dialects = dialects.Unsure()
	}

	if configFlag == "" && strings.HasSuffix(configSource, ".skylint.json") {
		cli.Writef(stderr, "skylint: using %s; unified lint config is ignored\n", configSource)
	}

	// --config is a deliberate choice, but not an obvious way to lose the bans.
	if configFlag != "" {
		if shadowed := lintconfig.Shadowed(cwd); shadowed != "" {
			cli.Writef(stderr, "skylint: warning: --config turns off the lint bans, requirements and checks of %s\n", shadowed)
		}
	}
	if err := registry.Register(lintrules.Policies(config.Policies, predeclared.Provider{})...); err != nil {
		cli.Writef(stderr, "skylint: failed to register the rules of the project: %v\n", err)
		return exitError
	}

	// The checks are registered without their code, so that settings can name
	// them. Only those that stay on are loaded, after the settings.
	unrun := lintrules.Unrun(config.Checks)
	if err := registry.Register(unrun...); err != nil {
		cli.Writef(stderr, "skylint: failed to register the checks of the project: %v\n", err)
		return exitError
	}

	// Apply config to registry
	if err := config.ApplyToRegistry(registry); err != nil {
		cli.Writef(stderr, "skylint: failed to apply config: %v%s\n", err, hintFor(err))
		return exitError
	}

	// Apply command-line selections in the order supplied, after config.
	for _, selection := range ruleFlagSelections(fs, args) {
		var err error
		if selection.enable {
			err = registry.Enable(parseCommaSeparated(selection.value)...)
		} else {
			err = registry.Disable(parseCommaSeparated(selection.value)...)
		}
		if err != nil {
			name := "disable"
			if selection.enable {
				name = "enable"
			}
			cli.Writef(stderr, "skylint: --%s: %v%s\n", name, err, hintFor(err))
			return exitError
		}
	}

	// Apply warnings-as-errors flag (overrides config file)
	warningsFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "warnings-as-errors" {
			warningsFlagSet = true
		}
	})
	if !warningsFlagSet {
		warningsAsErrors = config.WarningsAsErrors
	}

	var known *baseline
	if baselineFlag != "" || writeBaselineFlag != "" {
		switch {
		case baselineFlag != "" && writeBaselineFlag != "":
			err = errors.New("--baseline cannot be combined with --write-baseline")
		case fixFlag || diffFlag || testFlag:
			err = errors.New("--baseline and --write-baseline cannot be combined with --fix, --diff or --test")
		case formatFlag == "sarif":
			// Code scanning would take a finding that is left out as fixed.
			err = errors.New("--baseline and --write-baseline cannot be combined with --format=sarif")
		default:
			known, err = openBaseline(cmp.Or(baselineFlag, writeBaselineFlag), writeBaselineFlag != "")
		}
		if err != nil {
			cli.Writef(stderr, "skylint: %v\n", err)
			return exitError
		}
	}

	var test *ruleTest
	if testFlag {
		if fixFlag || diffFlag || formatFlag != "text" {
			err = errors.New("--test cannot be combined with --fix, --diff or --format")
		} else if test, err = newRuleTest(registry, config); err == nil && test.runsChecks(config) && !pluginsFlag {
			err = errors.New("--test cannot test checks with --plugins=false")
		}
		if err != nil {
			cli.Writef(stderr, "skylint: %v\n", err)
			return exitError
		}
	}

	if fixChecksFlag && (!fixFlag || !pluginsFlag) {
		cli.Writeln(stderr, "skylint: --fix-checks requires --fix, without --plugins=false")
		return exitError
	}

	// Create reporter based on format (validated up front, also in fix mode)
	var reporter linter.Reporter
	switch formatFlag {
	case "text":
		reporter = linter.NewTextReporter()
	case "rich":
		reporter = &richReporter{options: richOptions}
	case "compact":
		reporter = linter.NewCompactReporter()
	case "json":
		reporter = linter.NewJSONReporter()
	case "github":
		reporter = linter.NewGitHubReporter()
	case "sarif":
		reporter = &sarifreport.Reporter{Root: sarifRoot, Version: version.String(), Rules: registry.AllRules(), Note: conflictNote}
	default:
		cli.Writef(stderr, "skylint: unknown format: %s\n", formatFlag)
		return exitError
	}

	if diffFlag && !fixFlag {
		cli.Writeln(stderr, "skylint: --diff requires --fix")
		return exitError
	}
	if formatFlag == "sarif" && diffFlag {
		cli.Writeln(stderr, "skylint: --format=sarif cannot be combined with --diff")
		return exitError
	}

	// Get paths to lint
	paths := fs.Args()
	if len(paths) == 0 {
		cli.Writeln(stderr, "skylint: no files specified")
		fs.Usage()
		return exitError
	}

	// The code of the project runs only for a command line that is in order.
	if err := loadChecks(ctx, registry, config, unrun, pluginsFlag, fixChecksFlag, stderr); err != nil {
		cli.Writef(stderr, "skylint: %v\n", err)
		return exitError
	}

	// Validate registry
	if err := registry.Validate(); err != nil {
		cli.Writef(stderr, "skylint: configuration error: %v\n", err)
		return exitError
	}

	// Fatal processing failures are reported on stderr without an incomplete
	// SARIF document that could resolve existing code-scanning alerts.
	fail := func(_ *linter.Result, prefix string, err error) int {
		cli.Writef(stderr, "skylint: %s%v\n", prefix, err)
		return exitError
	}

	if note := dialects.NameFiles(paths); note != "" {
		cli.Writef(stderr, "skylint: %s\n", note)
	}
	for _, warning := range dialects.Warnings() {
		cli.Writef(stderr, "skylint: warning: %s\n", warning)
	}

	// Create driver and run linter
	driver := newDriver(registry, dialects, loadCache)
	if driver.ExcludeDirectories, err = filekind.ParseExcludes(excludeFlag); err != nil {
		cli.Writef(stderr, "skylint: %v\n", err)
		return exitError
	}
	driver.CaptureSources = formatFlag == "sarif" || formatFlag == "rich" || known != nil
	result, err := driver.Run(ctx, paths)
	if formatFlag == "sarif" && result != nil && result.Files == 0 {
		if err != nil {
			cli.Writef(stderr, "skylint: %v\n", err)
		}
		cli.Writeln(stderr, "skylint: no files to lint; SARIF report not written")
		return exitError
	}
	discoveryErr := err
	if err != nil {
		if result == nil || ctx.Err() != nil {
			return fail(result, "", err)
		}
		result.Errors = append(result.Errors, linter.FileError{Err: err})
		if formatFlag != "sarif" && (formatFlag != "rich" || diffFlag) {
			cli.Writef(stderr, "skylint: %v\n", err)
		}
	}

	if testFlag {
		return test.report(stdout, stderr, config, result)
	}

	if known != nil {
		rules, err := ranRules(registry, config, pluginsFlag)
		if err != nil {
			return fail(result, "", err)
		}
		if writeBaselineFlag != "" {
			// What a failed run did not find must not be taken as fixed, nor
			// what it did find as accepted.
			if len(result.Errors) > 0 {
				for _, failure := range result.Errors {
					if failure.Path != "" {
						cli.Writef(stderr, "skylint: %s: %v\n", failure.Path, failure.Err)
					}
				}
				cli.Writef(stderr, "skylint: %s is not written, since the run failed\n", writeBaselineFlag)
				return exitError
			}
			if err := known.write(writeBaselineFlag, stderr, result, rules); err != nil {
				return fail(result, "failed to write the baseline: ", err)
			}
			return exitOK
		}
		if err := known.apply(stderr, result, rules); err != nil {
			return fail(result, "", err)
		}
	}

	// An incomplete scan cannot produce SARIF. If only project checks
	// failed, independent fixes can still run before we withhold the report.
	if formatFlag == "sarif" && (!fixFlag || slices.ContainsFunc(result.Errors, func(f linter.FileError) bool {
		return !linter.IsCheckFailure(f.Err)
	})) && refuseIncompleteSARIF(stderr, result) {
		return exitError
	}

	note := ""
	if fixFlag {
		note = withheldNote(result, doubt)
	}
	if note == "" && formatFlag != "json" { // JSON has the reason for each file
		if note = conflictNote(result, func(path string) string { return path }); note != "" {
			note = "note: " + note
		}
	}
	if note != "" {
		cli.Writef(stderr, "skylint: %s\n", note)
	}

	// Handle --fix mode
	if fixFlag {
		fixableCount := linter.FixableCount(result.Findings)
		if fixableCount == 0 {
			cli.Writeln(stderr, "skylint: no fixable issues found")
		} else {
			fixResults, fixErr := driver.FixFilesUntilStable(ctx, result.Findings, 10)
			if fixErr != nil {
				if ctx.Err() != nil {
					return fail(result, "failed to compute fixes: ", fixErr)
				}
				cli.Writef(stderr, "skylint: failed to compute some fixes: %v\n", fixErr)
			}

			// Count total fixes
			totalApplied := 0
			totalSkipped := 0
			filesChanged := 0
			var checkErrors []linter.FileError
			for _, fr := range fixResults {
				checkErrors = append(checkErrors, fr.CheckErrors...)
				totalApplied += fr.AppliedFixes
				totalSkipped += fr.SkippedFixes
				if fr.HasChanges() {
					filesChanged++
				}
			}

			retainCheckFailures(result, checkErrors)
			if err := ctx.Err(); err != nil {
				return fail(result, "", err)
			}
			if diffFlag {
				// Show diff without applying
				for _, fr := range fixResults {
					if fr.HasChanges() {
						cli.Writef(stdout, "%s", fr.Diff())
					}
				}
				cli.Writef(stderr, "\nWould fix %d issue(s) in %d file(s)", totalApplied, filesChanged)
				if totalSkipped > 0 {
					cli.Writef(stderr, " (%d skipped due to conflicts)", totalSkipped)
				}
				cli.Writeln(stderr)
			} else {
				// Apply fixes
				if err := linter.WriteFixResults(fixResults); err != nil {
					return fail(result, "failed to write fixes: ", err)
				}
				cli.Writef(stderr, "Fixed %d issue(s) in %d file(s)", totalApplied, filesChanged)
				if totalSkipped > 0 {
					cli.Writef(stderr, " (%d skipped due to conflicts)", totalSkipped)
				}
				cli.Writeln(stderr)

				// Re-lint so the report and exit code reflect what remains.
				if filesChanged > 0 {
					relinted, err := driver.Run(ctx, paths)
					if err != nil && (relinted == nil || ctx.Err() != nil) {
						return fail(relinted, "", err)
					}
					if formatFlag == "sarif" && relinted.Files == 0 {
						if err != nil {
							cli.Writef(stderr, "skylint: %v\n", err)
						}
						cli.Writeln(stderr, "skylint: no files to lint after fixes; SARIF report not written")
						return exitError
					}
					retainDiscoveryFailures(relinted, discoveryErr, err)
					retainCheckFailures(relinted, result.Errors)
					if formatFlag == "sarif" && refuseIncompleteSARIF(stderr, relinted) {
						return exitError
					}
					result = relinted
				}
			}
			if fixErr != nil {
				result.Errors = append(result.Errors, linter.FileError{Err: fixErr})
			}
		}

		if formatFlag == "sarif" && refuseIncompleteSARIF(stderr, result) {
			return exitError
		}
		// Diff output has no findings reporter, so report file errors here.
		if diffFlag {
			for _, failure := range result.Errors {
				if failure.Path != "" {
					cli.Writef(stderr, "skylint: %s: %v\n", failure.Path, failure.Err)
				}
			}
		}
		// In diff mode nothing was applied, so stdout carries only the diff.
		if !diffFlag {
			if err := reporter.Report(stdout, result); err != nil {
				cli.Writef(stderr, "skylint: failed to report results: %v\n", err)
				return exitError
			}
		}
		return exitCodeFor(result, warningsAsErrors)
	}

	// Report results
	if err := reporter.Report(stdout, result); err != nil {
		cli.Writef(stderr, "skylint: failed to report results: %v\n", err)
		return exitError
	}

	return exitCodeFor(result, warningsAsErrors)
}

// richReporter renders excerpts from the exact source snapshots used by the linter.
type richReporter struct{ options diagnostic.Options }

func (r *richReporter) Report(w io.Writer, result *linter.Result) error {
	view := r.options.View(w)
	findings := result.SortedFindings()
	separator := ""
	write := func(text string) error {
		_, err := io.WriteString(w, separator+text)
		separator = "\n"
		return err
	}
	for i := 0; i < len(findings); {
		j := i + 1
		for j < len(findings) && findings[j].FilePath == findings[i].FilePath {
			j++
		}
		group := make([]diagnostic.Finding, 0, j-i)
		for _, f := range findings[i:j] {
			d := diagnostic.Finding{Path: f.FilePath, Severity: f.Severity.String(), Code: f.Rule, Message: f.Message,
				Primary: diagnostic.Span{Line: f.Line, Column: f.Column, EndLine: f.EndLine, EndColumn: f.EndColumn}}
			if f.Replacement != nil && !f.FixWithheld {
				d.Help = "Preview fixes with sky lint --fix --diff on the same files."
			}
			group = append(group, d)
		}
		src := view.Capture(result.Sources[findings[i].FilePath], group, false)
		for _, f := range group {
			if err := write(view.Render(f, src)); err != nil {
				return err
			}
		}
		i = j
	}
	for _, failure := range result.Errors {
		f := diagnostic.Finding{Path: failure.Path, Severity: "error", Message: fmt.Sprint(failure.Err)}
		if err := write(view.Render(f, nil)); err != nil {
			return err
		}
	}
	if len(result.Errors) > 0 {
		return write("Incomplete lint: " + diagnostic.Count(len(result.Errors), "processing error") + "\n")
	}
	if len(findings) > 1 {
		var summary string
		errors, warnings := result.ErrorCount(), result.WarningCount()
		if errors+warnings == len(findings) {
			summary = diagnostic.Summary(result.Files, errors, warnings)
		} else {
			summary = diagnostic.Count(len(findings), "finding") + " in " + diagnostic.Count(result.Files, "file")
		}
		return write(summary + "\n")
	}
	if len(findings) == 0 {
		return write(diagnostic.Summary(result.Files, 0, 0) + "\n")
	}
	return nil
}

// listRulesHint follows errors about rule names.
const listRulesHint = "\n(run `skylint --list-rules` for rule names and `skylint --list-categories` for categories)"

// hintFor returns listRulesHint for unknown-name errors and "" otherwise.
func hintFor(err error) string {
	if errors.Is(err, linter.ErrUnknownRule) {
		return listRulesHint
	}
	return ""
}

// loadLintConfig reads the explicit JSON config, or the one of the project. It also
// returns the unified config if the rules come from it, and nil otherwise.
func loadLintConfig(path, dir string) (*linter.Config, lintconfig.Source, *skyconfig.Config, error) {
	if path != "" {
		rules, err := linter.LoadConfigWith(path, os.ReadFile)
		return rules, lintconfig.Source{Path: path, JSON: true}, nil, err
	}
	source, err := lintconfig.Find(dir)
	if err != nil {
		return nil, source, nil, err
	}
	var project *skyconfig.Config
	rules, err := source.Load(func(path string) (*skyconfig.Config, error) {
		var err error
		project, err = loader.LoadConfig(path)
		return project, err
	})
	return rules, source, project, err
}

// registerStaticPolicies adds the bans and requirements that the configuration
// of the working directory states without running code.
func registerStaticPolicies(registry *linter.Registry) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	source, err := lintconfig.Find(cwd)
	if err != nil || source.JSON {
		return err
	}
	config, err := source.Load(skyconfig.LoadStaticConfig)
	if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		if !lintconfig.MentionsPolicies(source.Path) {
			return nil
		}
		return fmt.Errorf("%s would have to run to list its rules", source.Path)
	}
	if err != nil {
		return err
	}
	if err := registry.Register(lintrules.Policies(config.Policies, predeclared.Provider{})...); err != nil {
		return err
	}
	return registry.Register(lintrules.Unrun(config.Checks)...)
}

// loadChecks gives each check that is on the code of the project, unless plugins
// is false, and then says how many did not run.
func loadChecks(ctx context.Context, registry *linter.Registry, config *linter.Config, unrun []*linter.Rule, plugins, fixes bool, stderr io.Writer) error {
	if len(config.Checks) == 0 {
		return nil
	}
	enabled, err := registry.EnabledRules()
	if err != nil {
		return err
	}
	var checks []linter.Check
	var placeholders []*linter.Rule
	for i, check := range config.Checks {
		if slices.Contains(enabled, unrun[i]) {
			checks, placeholders = append(checks, check), append(placeholders, unrun[i])
		}
	}
	if len(checks) == 0 {
		return nil
	}
	if !plugins {
		cli.Writef(stderr, "skylint: note: %d check(s) of the project did not run (--plugins=false)\n", len(checks))
		return nil
	}
	rules, err := starcheck.Rules(ctx, config.ChecksDir, checks, starcheck.Options{
		Print: func(message string) { cli.Writeln(stderr, message) },
		Fixes: fixes,
	})
	if err != nil {
		return err
	}
	for i, rule := range rules {
		placeholders[i].Doc, placeholders[i].Run = rule.Doc, rule.Run
	}
	return nil
}

// conflictNote says once that marker files of two hosts leave open whose files are
// linted, or returns "".
func conflictNote(result *linter.Result, name func(path string) string) string {
	var reasons []classifier.Reason
	for _, path := range slices.Sorted(maps.Keys(result.Dialects)) {
		reasons = append(reasons, result.Dialects[path].Reason)
	}
	return classifier.ConflictNote(reasons, name)
}

// withheldNote tells about the fixes that are not applied because marker files of two
// hosts, or the doubt about the config, leave open whose the files are. It returns ""
// if there are none.
func withheldNote(result *linter.Result, doubt string) string {
	count, first := 0, ""
	for _, f := range result.Findings {
		if !f.FixWithheld {
			continue
		}
		if count++; first == "" {
			first = strings.Join(result.Dialects[f.FilePath].Reason.Conflict, " and ")
		}
	}
	if count == 0 {
		return ""
	}
	if doubt != "" {
		return fmt.Sprintf("note: %d fix(es) for Bazel not applied: %s", count, doubt)
	}
	return fmt.Sprintf("note: %d fix(es) for Bazel not applied: found %s; %s", count, first, classifier.SayWhose)
}

// exitCodeFor maps lint results to a process exit code.
func exitCodeFor(result *linter.Result, warningsAsErrors bool) int {
	if result.HasErrors() || len(result.Errors) > 0 {
		return exitError
	}
	if result.HasWarnings() {
		if warningsAsErrors {
			return exitError
		}
		return exitWarning
	}
	return exitOK
}

// listRules outputs all available rules.
func listRules(w io.Writer, registry *linter.Registry) int {
	rules := registry.AllRules()
	if len(rules) == 0 {
		cli.Writeln(w, "No rules registered")
		return exitOK
	}

	cli.Writef(w, "Available rules (%d total):\n\n", len(rules))

	// Group by category
	categories := registry.Categories()
	for _, cat := range categories {
		catRules := registry.RulesByCategory(cat)
		if len(catRules) == 0 {
			continue
		}

		cli.Writef(w, "%s (%d rules):\n", cat, len(catRules))
		for _, rule := range catRules {
			cli.Writef(w, "  %-30s  %s\n", rule.Name, rule.Doc)
		}
		cli.Writeln(w)
	}

	return exitOK
}

// listCategories outputs all rule categories.
func listCategories(w io.Writer, registry *linter.Registry) int {
	categories := registry.Categories()
	if len(categories) == 0 {
		cli.Writeln(w, "No categories found")
		return exitOK
	}

	cli.Writef(w, "Available categories (%d total):\n\n", len(categories))
	for _, cat := range categories {
		rules := registry.RulesByCategory(cat)
		cli.Writef(w, "  %-20s  %d rules\n", cat, len(rules))
	}

	return exitOK
}

// explainRule shows detailed information about a specific rule.
func explainRule(stdout, stderr io.Writer, registry *linter.Registry, ruleName string) int {
	found, ok := registry.Rule(ruleName)
	if !ok {
		cli.Writef(stderr, "skylint: unknown rule: %s\n", ruleName)
		cli.Writeln(stderr, "\nUse --list-rules to see all available rules")
		return exitError
	}

	cli.Writef(stdout, "Rule: %s\n", found.Name)
	cli.Writef(stdout, "Category: %s\n", found.Category)
	cli.Writef(stdout, "Severity: %s\n", found.Severity.String())
	cli.Writef(stdout, "Auto-fix: %v\n", found.AutoFix)
	cli.Writeln(stdout)
	cli.Writef(stdout, "Description:\n  %s\n", found.Doc)
	if found.URL != "" {
		cli.Writeln(stdout)
		cli.Writef(stdout, "Documentation:\n  %s\n", found.URL)
	}

	return exitOK
}

// parseCommaSeparated parses a comma-separated string into a slice.
type ruleFlagSelection struct {
	enable bool
	value  string
}

// ruleFlagSelections walks the same prefix accepted by flag.Parse. Inspecting
// registered flag types avoids treating another flag's value as a selection.
func ruleFlagSelections(fs *flag.FlagSet, args []string) []ruleFlagSelection {
	var result []ruleFlagSelection
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		nameValue := strings.TrimPrefix(arg, "-")
		nameValue = strings.TrimPrefix(nameValue, "-")
		name, value, hasValue := strings.Cut(nameValue, "=")
		f := fs.Lookup(name)
		if f == nil {
			break
		} // flag.Parse already rejects this case
		if !hasValue {
			b, isBool := f.Value.(interface{ IsBoolFlag() bool })
			if !isBool || !b.IsBoolFlag() {
				i++
				if i >= len(args) {
					break
				}
				value = args[i]
			}
		}
		if name == "enable" || name == "disable" {
			result = append(result, ruleFlagSelection{enable: name == "enable", value: value})
		}
	}
	return result
}

func parseCommaSeparated(s string) []string {
	if s == "" {
		return nil
	}

	parts := strings.Split(s, ",")
	var result []string
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// retainDiscoveryFailures keeps the first scan's incomplete-coverage error
// even when a subsequent fix-mode scan succeeds. Identical repeated errors
// are reported only once.
func retainDiscoveryFailures(result *linter.Result, first, second error) {
	if first != nil {
		result.Errors = append(result.Errors, linter.FileError{Err: first})
	}
	if second != nil && (first == nil || second.Error() != first.Error()) {
		result.Errors = append(result.Errors, linter.FileError{Err: second})
	}
}

// A clean second scan must not erase an earlier failed check. Avoid
// duplicating identical failures when the same check fails on both scans.
func retainCheckFailures(result *linter.Result, initial []linter.FileError) {
	if len(initial) == 0 {
		return
	}
	type key struct{ path, message string }
	seen := make(map[key]bool, len(result.Errors))
	for _, failure := range result.Errors {
		seen[key{failure.Path, failure.Err.Error()}] = true
	}
	for _, failure := range initial {
		if linter.IsCheckFailure(failure.Err) && !seen[key{failure.Path, failure.Err.Error()}] {
			result.Errors = append(result.Errors, failure)
		}
	}
}

// An incomplete report can resolve existing code-scanning alerts even when
// its invocation is marked unsuccessful, so do not emit one for upload.
func refuseIncompleteSARIF(stderr io.Writer, result *linter.Result) bool {
	if len(result.Errors) == 0 {
		return false
	}
	for _, failure := range result.Errors {
		if failure.Path != "" {
			cli.Writef(stderr, "skylint: %s: %v\n", failure.Path, failure.Err)
		} else {
			cli.Writef(stderr, "skylint: %v\n", failure.Err)
		}
	}
	cli.Writeln(stderr, "skylint: incomplete scan; SARIF report not written")
	return true
}
