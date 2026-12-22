package main

import (
	"fmt"
	"strings"

	"github.com/fatih/color"
)

var (
	fgGreen   = color.New(color.FgGreen)
	fgMagenta = color.New(color.FgMagenta)
	fgCyan    = color.New(color.FgCyan)
	fgYellow  = color.New(color.FgYellow)
	darkGrey  = color.RGB(90, 90, 90)
	bio       = color.New(color.Bold, color.Italic)
)

// colorOutput is whether the log is coloured. It is not until the config says
// so or applyDefaults finds a terminal.
func colorOutput() bool {
	on := config.ACARSProcessorSettings.ColorOutput
	return on != nil && *on && config.ACARSProcessorSettings.LogFormat != "json"
}

// Render n strings using c color, returning a string with color escape sequences
func ColorSprintf(c color.Color, n ...any) string {
	if colorOutput() {
		c.EnableColor()
	} else {
		c.DisableColor()
	}
	format, isText := n[0].(string)
	switch {
	case !isText:
		// Printed one at a time: passing n on whole would make go vet read
		// every caller as a print call.
		parts := make([]string, len(n))
		for i, value := range n {
			parts[i] = fmt.Sprint(value)
		}
		return c.Sprint(strings.Join(parts, " "))
	case len(n) == 1:
		return c.Sprint(format)
	}
	return c.Sprint(fmt.Sprintf(format, n[1:]...))
}

// green
func Success(s ...any) string {
	return ColorSprintf(*fgGreen, s...)
}

// magenta
func Content(s ...any) string {
	return ColorSprintf(*fgMagenta, s...)
}

// cyan
func Note(s ...any) string {
	return ColorSprintf(*fgCyan, s...)
}

// yellow
func Attention(s ...any) string {
	return ColorSprintf(*fgYellow, s...)
}

// grey
func Aside(s ...any) string {
	return ColorSprintf(*darkGrey, s...)
}

// bold+italic
func Emphasised(s ...any) string {
	return ColorSprintf(*bio, s...)
}

// Custom
func Custom(c *color.Color, s ...any) string {
	return ColorSprintf(*c, s...)
}
