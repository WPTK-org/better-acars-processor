package config

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// The YAML library ends a line at \n, \r\n and \r, and at three characters that an
// editor shows inside a line: U+0085, U+2028 and U+2029. A text in which nodes are
// looked up is cut into the same lines here. A person is told the line an editor shows.

var windowsEnd = regexp.MustCompile(`\r+\n`)

// byteOrderMark is what some Windows programs write at the start of a file. It is of no line.
const byteOrderMark = "\ufeff"

// plainEnds is text with a \n for each \r\n, and no byte order mark. A \r before a \r\n ends
// a line of its own, so a file with \r\r\n has \r\n\r\n in its place after the first edit.
func plainEnds(text string) string {
	text = strings.TrimLeft(text, byteOrderMark)
	return windowsEnd.ReplaceAllStringFunc(text, func(end string) string { return strings.Repeat("\n", len(end)-1) })
}

var otherEnds = strings.NewReplacer("\r", "\r\n", "\u0085", "\u0085\n", "\u2028", "\u2028\n", "\u2029", "\u2029\n")

// textLines is the lines of a text with plain ends: line n of a node is at n-1. A line
// that does not end with a \n keeps its own end.
func textLines(text string) []string {
	return strings.Split(strings.TrimSuffix(otherEnds.Replace(text), "\n"), "\n")
}

// withoutEnd is a line without its end.
func withoutEnd(line string) string { return strings.TrimRight(line, "\n\r\u0085\u2028\u2029") }

// joinLines is the text of lines, with a \n after each but the last that has no end of its
// own. An empty one after a \r gets a \r too, or the two would be one line end.
func joinLines(lines []string) string {
	var out strings.Builder
	for i, line := range lines {
		end := "\n"
		if line == "" && strings.HasSuffix(out.String(), "\r") {
			end = "\r"
		}
		if i == len(lines)-1 || line != withoutEnd(line) {
			end = ""
		}
		out.WriteString(line + end)
	}
	return out.String()
}

// editorLines is the number an editor shows for each of the lines, and for one after them.
func editorLines(lines []string) []int {
	shown := make([]int, len(lines)+1)
	shown[0] = 1
	for i, line := range lines {
		shown[i+1] = shown[i]
		if strings.HasSuffix(line, "\r") || line == withoutEnd(line) {
			shown[i+1]++
		}
	}
	return shown
}

// editorLine is the line an editor shows for what is at the place at in text.
func editorLine(text string, at int) int {
	lines := textLines(plainEnds(text[:at+1]))
	return editorLines(lines)[len(lines)-1]
}

// countAsEditor gives the nodes under n, which lines was read as, the line numbers that
// an editor shows, for what people are told. They are no places in lines after it.
func countAsEditor(n *yaml.Node, lines []string) {
	shown := editorLines(lines)
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Line > 0 {
			n.Line = shown[n.Line-1]
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(n)
}
