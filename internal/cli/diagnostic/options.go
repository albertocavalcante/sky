package diagnostic

import (
	"flag"
	"fmt"
	"io"
	"strings"
)

// Options only affect the rich reporter. Machine formats ignore styling.
type Options struct {
	Color   string
	Links   bool
	NoColor bool
}

func (o *Options) Bind(fs *flag.FlagSet) {
	fs.StringVar(&o.Color, "color", "auto", "color in rich output: auto, always, never")
	fs.BoolVar(&o.NoColor, "no-color", false, "disable rich output color even when forced")
	fs.BoolVar(&o.Links, "hyperlinks", false, "link local files in rich terminal output")
}

func (o Options) Validate() error {
	switch o.Color {
	case "auto", "always", "never":
		return nil
	default:
		return fmt.Errorf("invalid --color %q (use auto, always or never)", o.Color)
	}
}

func (o Options) View(w io.Writer) View {
	if o.NoColor {
		o.Color = "never"
	}
	return New(w, o.Color, o.Links)
}

// Count formats regular plurals in report summaries.
func Count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

func Summary(files, errors, warnings int) string {
	if errors+warnings == 0 {
		return "Checked " + Count(files, "file") + ", no issues found"
	}
	var counts []string
	if errors > 0 {
		counts = append(counts, Count(errors, "error"))
	}
	if warnings > 0 {
		counts = append(counts, Count(warnings, "warning"))
	}
	return strings.Join(counts, ", ") + " in " + Count(files, "file")
}
