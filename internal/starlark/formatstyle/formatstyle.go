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
