package skyfmt

import (
	"errors"
	"fmt"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
)

// defaultStyle is the name of what skyfmt writes without --style: the style that the
// dialect file of the project names for the file, or the style of Sky.
const defaultStyle = "default"

// styleChoice is a style that the user chose by name.
type styleChoice struct {
	name  string
	style formatstyle.Style
}

// findStyle returns the style with a name. The empty name is the default.
func findStyle(name string) (styleChoice, error) {
	if name == "" || name == defaultStyle {
		return styleChoice{name: defaultStyle}, nil
	}
	style, ok := formatstyle.Find(name)
	if !ok {
		return styleChoice{}, fmt.Errorf("unknown style %q (known: %s)", name, styleNames())
	}
	return styleChoice{name, style}, nil
}

// findStyles returns the two styles of --compare.
func findStyles(names string) (a, b styleChoice, err error) {
	first, second, ok := strings.Cut(names, ",")
	first, second = strings.TrimSpace(first), strings.TrimSpace(second)
	if !ok || first == "" || second == "" || strings.Contains(second, ",") {
		return a, b, fmt.Errorf("--compare needs two styles, as in --compare=default,lucicfg (known: %s)", styleNames())
	}
	if first == second {
		return a, b, errors.New("--compare needs two different styles")
	}
	if a, err = findStyle(first); err != nil {
		return a, b, err
	}
	b, err = findStyle(second)
	return a, b, err
}

func styleNames() string {
	return strings.Join(append([]string{defaultStyle}, formatstyle.Names()...), ", ")
}

// apply returns the rule with the style. The default keeps the style of the rule.
func (c styleChoice) apply(r rule) rule {
	if c.name != defaultStyle {
		r.style = c.style
	}
	return r
}
