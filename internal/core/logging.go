package core

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
)

var (
	fgGreen   = color.New(color.FgGreen)
	fgMagenta = color.New(color.FgMagenta)
	fgCyan    = color.New(color.FgCyan)
	fgYellow  = color.New(color.FgYellow)
	darkGrey  = color.RGB(90, 90, 90)
	bio       = color.New(color.Bold, color.Italic)
)

// colored is apart from Settings, which a new run replaces while the web server
// goes on logging.
var colored atomic.Bool

// ColorOutput is whether the log is coloured. It is not until the config says
// so or applyDefaults finds a terminal.
func ColorOutput() bool { return colored.Load() }

// SetColorOutput has the log coloured as s asks.
func SetColorOutput(s ACARSProcessorSettings) {
	colored.Store(s.ColorOutput != nil && *s.ColorOutput && s.LogFormat != "json")
}

// Render n strings using c color, returning a string with color escape sequences
func ColorSprintf(c color.Color, n ...any) string {
	if ColorOutput() {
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

func ConfigureLogging() {
	SetColorOutput(*Settings)
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp:    true,
		ForceColors:      ColorOutput(),
		DisableColors:    !ColorOutput(),
		DisableTimestamp: Settings.LogHideTimestamps,
	})
	if Settings.LogFormat == "json" {
		log.SetFormatter(&log.JSONFormatter{DisableTimestamp: Settings.LogHideTimestamps})
	}
	loglevel := strings.ToLower(Settings.LogLevel)
	if l, err := log.ParseLevel(loglevel); err == nil {
		log.SetLevel(l)
	} else {
		log.SetLevel(log.InfoLevel)
	}
}
