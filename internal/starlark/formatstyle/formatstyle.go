// Package formatstyle describes the styles of formatters as data. Package formatter has
// the code for them: see formatter.InStyle.
package formatstyle

import "slices"

// Style is how a formatter writes a file. It is the complete style of a tool: users
// choose one by its name and not its parts. The zero value is the style of Sky.
type Style struct {
	Name         string
	TightClosing bool // see formatter.TightClosing
}

var styles = []Style{
	// lucicfg fmt is buildifier of October 2022:
	// https://chromium.googlesource.com/infra/luci/luci-go/+/257a393fd33273741cd4dc182ebf0ab4635ffaea/go.mod
	{Name: "lucicfg", TightClosing: true},
	// The brackets changed in 10.3.0, which is the style of Sky. Version 10.1.0
	// writes the same as 10.2.0, and so does 8.5.1, except for a comment before "):".
	{Name: "buildifier@10.2", TightClosing: true},
}

// Find returns the style with a name.
func Find(name string) (style Style, ok bool) {
	i := slices.IndexFunc(styles, func(s Style) bool { return s.Name == name })
	if i < 0 {
		return Style{}, false
	}
	return styles[i], true
}

// Names returns the names of the styles in alphabetical order.
func Names() []string {
	names := make([]string, len(styles))
	for i, s := range styles {
		names[i] = s.Name
	}
	slices.Sort(names)
	return names
}
