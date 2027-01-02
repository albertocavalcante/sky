package dialectfile

import (
	"maps"
	"slices"
	"strings"
)

// Style is how the formatter of a host differs from that of Sky. It is the complete
// style of a tool. A dialect file cannot choose the parts.
type Style struct {
	TightClosing bool // see formatter.TightClosing
}

// styles are the values of the setting format_style.
var styles = map[string]Style{
	// lucicfg fmt is buildifier of October 2022:
	// https://chromium.googlesource.com/infra/luci/luci-go/+/257a393fd33273741cd4dc182ebf0ab4635ffaea/go.mod
	"lucicfg": {TightClosing: true},
}

func styleNames() string {
	return strings.Join(slices.Sorted(maps.Keys(styles)), ", ")
}
