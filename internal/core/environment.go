package core

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ${NAME}, with the $ before it if there is one: $${NAME} is an escape. The
// other forms, such as ${NAME:-default}, say what an unset NAME means.
var variablePattern = regexp.MustCompile(`\$?\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// UnsetVariables warns about each ${NAME} in the config whose NAME is not in
// the environment. Comments are skipped.
func UnsetVariables(config string) (warnings []string) {
	for i, line := range strings.Split(config, "\n") {
		for _, variable := range variablePattern.FindAllString(WithoutComment(line), -1) {
			if strings.HasPrefix(variable, "$$") {
				continue
			}
			if _, set := os.LookupEnv(variable[2 : len(variable)-1]); !set {
				warnings = append(warnings, fmt.Sprintf("line %d: %s is not set, so it is replaced with nothing", i+1, variable))
			}
		}
	}
	return warnings
}

// WithoutComment cuts a YAML comment off a line. A line that is not valid YAML on
// its own is returned whole. The \r of a Windows line end goes too, or it would be
// taken for a part of the comment.
func WithoutComment(line string) string {
	line = strings.TrimSuffix(line, "\r")
	text := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(text, "#") {
		return line[:len(line)-len(text)]
	}
	var node yaml.Node
	if !strings.Contains(line, "#") || yaml.Unmarshal([]byte(line), &node) != nil {
		return line
	}
	return strings.TrimSuffix(line, commentIn(&node))
}

// commentIn is the comment in what was read of one line, which has one at most.
func commentIn(n *yaml.Node) string {
	comment := cmp.Or(n.HeadComment, n.LineComment, n.FootComment)
	for _, child := range n.Content {
		comment = cmp.Or(comment, commentIn(child))
	}
	return comment
}
