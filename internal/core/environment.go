package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ${NAME}, with the $ before it if there is one: $${NAME} is an escape. The
// other forms, such as ${NAME:-default}, say what an unset NAME means.
var variablePattern = regexp.MustCompile(`\$?\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// unsetVariables warns about each ${NAME} in the config whose NAME is not in
// the environment. Comments are skipped.
func unsetVariables(config string) (warnings []string) {
	for i, line := range strings.Split(config, "\n") {
		for _, variable := range variablePattern.FindAllString(withoutComment(line), -1) {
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

// withoutComment cuts a YAML comment off a line. A # starts one at the start of
// the line or after a space, unless it is inside quotes. A line that is not
// valid YAML on its own is returned whole.
func withoutComment(line string) string {
	for i := range len(line) {
		if line[i] != '#' || (i > 0 && line[i-1] != ' ' && line[i-1] != '\t') {
			continue
		}
		// Inside quotes, what comes before is an unfinished string.
		var node yaml.Node
		if yaml.Unmarshal([]byte(line[:i]), &node) == nil {
			return line[:i]
		}
	}
	return line
}
