// Package skyedit previews a single source edit. The caller owns persistence.
package skyedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/albertocavalcante/bazel-cst-go/depedit"
	"github.com/albertocavalcante/sky/internal/depfile"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/version"
)

const usage = `Usage: sky edit remove deps --target //pkg:name --label :dep (--direct | --branch :key) [options]

Preview removal of one local dependency from a java_library. Never writes files.
Choose --direct for the unconditional list or --branch for one select arm.

  --workspace DIR   Bazel repository root (default current directory)
  --stdin           Read replacement BUILD input from stdin for this package
  --output FORMAT   diff (default) or json
  --check           Exit 2 when a change is proposed
  --require-match   Treat an absent dependency as a refusal
  -h, --help        Print this help

Examples:
  sky edit --version
  sky edit remove deps --target //app:lib --label :util --direct
  sky edit remove deps --target //:app --label :both --branch :linux --output=json

Exit 0 for success, 1 for errors, 2 for a change under --check, 3 for refusal.
Run a plugin named edit with sky plugin run edit.
`

type options struct {
	request               depedit.Request
	root, pkg, output     string
	stdin, check, require bool
}

func parse(args []string) (options, error) {
	var o options
	if len(args) < 2 || args[0] != "remove" || args[1] != "deps" {
		return o, errors.New("expected remove deps")
	}

	values := make(map[string]string)
	for i := 2; i < len(args); i++ {
		key, v, set := strings.Cut(args[i], "=")
		if _, ok := values[key]; ok {
			return o, fmt.Errorf("repeated option %q", key)
		}
		switch key {
		case "--direct", "--check", "--stdin", "--require-match":
			if set {
				return o, fmt.Errorf("%s takes no value", key)
			}
			v = "true"
		case "--branch", "--target", "--label", "--workspace", "--output":
			if !set {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "-") {
					return o, fmt.Errorf("missing value for %s", key)
				}
				v = args[i]
			}
			if v == "" {
				return o, fmt.Errorf("empty value for %s", key)
			}
		default:
			return o, fmt.Errorf("unexpected argument %q", key)
		}
		values[key] = v
	}

	o.request = depedit.Request{
		Target: values["--target"],
		Label:  values["--label"],
		Branch: values["--branch"],
		Direct: values["--direct"] != "",
	}
	pkg, _, ok := depedit.ParseTarget(o.request.Target)
	if !ok || !depedit.ValidLabel(o.request.Label) {
		return o, errors.New("provide --target //pkg:name and --label :dep or //pkg:dep")
	}
	if o.request.Direct == (o.request.Branch != "") || !o.request.Direct && !depedit.ValidLabel(o.request.Branch) {
		return o, errors.New("choose exactly one of --direct or --branch LABEL")
	}

	o.pkg = pkg
	o.root = values["--workspace"]
	if o.root == "" {
		o.root = "."
	}
	o.output = values["--output"]
	if o.output == "" {
		o.output = "diff"
	}
	if o.output != "diff" && o.output != "json" {
		return o, errors.New("--output must be diff or json")
	}
	o.stdin = values["--stdin"] != ""
	o.check = values["--check"] != ""
	o.require = values["--require-match"] != ""
	return o, nil
}

// Run implements sky edit in the full bundle without executable or plugin lookup.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--version" {
		return printTo(stdout, "sky edit "+version.String()+"\n", 0)
	}
	helpRequested := len(args) > 0 &&
		(args[len(args)-1] == "--help" || args[len(args)-1] == "-h") &&
		(len(args) == 1 ||
			len(args) == 2 && args[0] == "remove" ||
			len(args) == 3 && args[0] == "remove" && args[1] == "deps")
	if helpRequested {
		return printTo(stdout, usage, 0)
	}
	o, err := parse(args)
	if err != nil {
		return printTo(stderr, "sky edit: "+err.Error()+"\nRun sky edit --help for usage.\n", 1)
	}
	r, src, after := preview(o, stdin)
	if o.output == "json" {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return 1
		}
		return r.Exit
	}
	if r.Status != "change" {
		return printTo(stderr, fmt.Sprintf("sky edit: %s: %s\n", r.Reason, r.Message), r.Exit)
	}
	diff := diffutil.Unified("a/"+*r.Path, "b/"+*r.Path, src, after)
	for _, c := range diff {
		unsafeDisplayChar := c != '\n' &&
			c != '\r' &&
			c != '\t' &&
			(unicode.IsControl(c) || unicode.Is(unicode.Cf, c))
		if unsafeDisplayChar {
			return printTo(stderr, "sky edit: unsafe display characters in diff, use --output=json\n", 1)
		}
	}
	return printTo(stdout, diff, r.Exit)
}

func printTo(w io.Writer, s string, code int) int {
	if _, err := io.WriteString(w, s); err != nil {
		return 1
	}
	return code
}

type edit struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Replacement string `json:"replacement"`
}
type location struct {
	Line   int     `json:"line"`
	Column int     `json:"column"`
	Branch *string `json:"branch"`
}
type result struct {
	Schema    string     `json:"schema"`
	Operation string     `json:"operation"`
	Scope     string     `json:"scope"`
	Status    string     `json:"status"`
	Reason    string     `json:"reason"`
	Exit      int        `json:"exit"`
	Path      *string    `json:"path"`
	Before    *string    `json:"before_sha256"`
	After     *string    `json:"after_sha256"`
	Edits     []edit     `json:"edits"`
	Locations []location `json:"locations"`
	Message   string     `json:"message"`
}

func (r result) outcome(status, reason, message string, code int) result {
	r.Status, r.Reason, r.Message, r.Exit = status, reason, message, code
	return r
}
func digest(src []byte) *string {
	h := fmt.Sprintf("%x", sha256.Sum256(src))
	return &h
}

func preview(o options, stdin io.Reader) (result, []byte, []byte) {
	r := result{
		Schema:    "sky.edit.result.v1",
		Operation: "remove",
		Scope:     "bazel",
		Edits:     []edit{},
		Locations: []location{},
	}
	var name string
	var src []byte
	var err error
	if o.stdin {
		name, err = depfile.Resolve(o.root, o.pkg)
		if err == nil {
			src, err = io.ReadAll(io.LimitReader(stdin, depfile.Limit+1))
		}
	} else {
		name, src, err = depfile.Read(o.root, o.pkg)
	}
	if name != "" {
		r.Path = &name
	}
	if err != nil || len(src) > depfile.Limit {
		switch {
		case errors.Is(err, depfile.ErrMissing):
			r = r.outcome("refused", "unmatched", err.Error(), 3)
		case errors.Is(err, depfile.ErrAmbiguous):
			r = r.outcome("refused", "ambiguous", err.Error(), 3)
		case errors.Is(err, depfile.ErrIgnored):
			r = r.outcome("refused", "protected", err.Error(), 3)
		case errors.Is(err, depfile.ErrNested), errors.Is(err, depfile.ErrPolicy):
			r = r.outcome("refused", "unsupported", err.Error(), 3)
		case name != "":
			r = r.outcome("error", "io", "Cannot read BUILD input within 4 MiB.", 1)
		default:
			r = r.outcome("error", "workspace", "Check the workspace marker, exclusion files and package path. Symlinks inside the workspace are unsupported.", 1)
		}
		return r, nil, nil
	}
	r.Before = digest(src)
	p := depedit.Plan(src, o.request)
	if at := p.Location.Start; p.Location.End > at && at >= 0 && p.Location.End <= len(src) {
		loc := location{
			Line:   1 + bytes.Count(src[:at], []byte("\n")),
			Column: at - bytes.LastIndexByte(src[:at], '\n'),
		}
		if !o.request.Direct {
			loc.Branch = &o.request.Branch
		}
		r.Locations = append(r.Locations, loc)
	}
	switch p.Status {
	case depedit.Changed:
		d := p.Delete
		if d.Start < 0 || d.End <= d.Start || d.End > len(src) {
			break
		}
		after := append(bytes.Clone(src[:d.Start]), src[d.End:]...)
		r.After = digest(after)
		r.Edits = []edit{{Start: d.Start, End: d.End}}
		code := 0
		if o.check {
			code = 2
		}
		where := "the unconditional list"
		if !o.request.Direct {
			where = "branch " + o.request.Branch
		}
		return r.outcome("change", "would_change", "Remove "+p.Label+" from "+where+" in "+p.Target+".", code), src, after
	case depedit.Absent:
		if o.require {
			return r.outcome("refused", "unmatched", "Dependency is already absent.", 3), nil, nil
		}
		r.After = r.Before
		return r.outcome("unchanged", "already_absent", "Dependency is already absent.", 0), nil, nil
	case depedit.Invalid:
		return r.outcome("error", "invalid_source", "Expected valid UTF-8 BUILD syntax.", 1), nil, nil
	case depedit.Ambiguous, depedit.Protected, depedit.Unsupported, depedit.Unmatched:
		return r.outcome("refused", string(p.Status), p.Reason, 3), nil, nil
	}
	return r.outcome("error", "invariant", "Could not verify the proposed edit.", 1), nil, nil
}
