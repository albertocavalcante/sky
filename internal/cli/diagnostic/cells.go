package diagnostic

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Keep tabs aligned with the source, independent of the gutter and clipping.
// One replacement rune per control preserves source coordinates.
func display(cluster string, col int) (string, int) {
	if cluster == "\t" {
		n := 4 - col%4
		return strings.Repeat(" ", n), n
	}
	if len(cluster) == 1 && cluster[0] >= 32 && cluster[0] < 127 {
		return cluster, 1
	}
	safe := Plain(cluster)
	return safe, uniseg.StringWidth(safe)
}

func expand(line sourceLine) (string, int) {
	var b sourceWriter
	col := 0
	g := uniseg.NewGraphemes(line.text)
	for g.Next() {
		text, w := display(g.Str(), col)
		offset, _ := g.Positions()
		b.cluster(line, offset, text)
		col += w
	}
	b.set(0)
	return b.String(), col
}

// excerpt maps a zero-based rune range to display cells, including a whole
// grapheme if a boundary falls inside it. Never slice a cluster at a margin.
func excerpt(line sourceLine, start, end, limit int) (string, int, int) {
	column, offset, left, right := 0, 0, -1, 0
	g := uniseg.NewGraphemes(line.text)
	for g.Next() {
		_, w := display(g.Str(), column)
		next := offset + utf8.RuneCountInString(g.Str())
		if next > start && offset < end {
			if left < 0 {
				left = column
			}
			right = column + w
		}
		column += w
		offset = next
	}
	if left < 0 || right == left {
		return "", 0, 0
	}
	if column <= limit {
		text, _ := expand(line)
		return text, left, right - left
	}

	// Reserve one cell at each clipped edge and leave context before the span.
	from := max(0, min(left-min(limit/3, max(0, limit-(right-left)-2)), column-limit+1))
	until := from + limit
	if from > 0 {
		until--
	}
	if until < column {
		until--
	}
	var b sourceWriter
	if from > 0 {
		b.WriteString("…")
	}
	g.Reset()
	col, first, last := 0, -1, 0
	for g.Next() {
		text, w := display(g.Str(), col)
		if col+w > until {
			break
		}
		if col >= from {
			if first < 0 {
				first = col
			}
			offset, _ := g.Positions()
			b.cluster(line, offset, text)
			last = col + w
		}
		col += w
	}
	b.set(0)
	if last < column {
		b.WriteString("…")
	}
	if first < 0 || left < first || left >= last {
		return "", 0, 0
	}
	indent := left - first
	if from > 0 {
		indent++
	}
	return b.String(), indent, min(right, last) - left
}
