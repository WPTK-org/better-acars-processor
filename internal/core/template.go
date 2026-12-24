package core

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"
)

// The text a receiver sends without a template of its own. It writes something
// also for a message with no tail code or text.
const DefaultTextTemplate = `{{ with index . "ACARSProcessor.TailCode" }}{{ . }}: {{ end }}{{ index . "ACARSProcessor.MessageText" | default "(no text)" }}`

// The functions receiver templates have on top of the built-in ones. They take
// the value last, so that it can be piped in.
var templateFuncs = template.FuncMap{
	// json writes a value as JSON, quotes and escapes included.
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
	"trunc": Trunc,
	// default gives fallback for a missing or empty value.
	"default": func(fallback, v any) any {
		if AsText(v) == "" {
			return fallback
		}
		return v
	},
	// code shows a value as Markdown code. A backtick in it becomes a look-alike,
	// so that it cannot end the code.
	"code": func(v any) string {
		text := strings.ReplaceAll(AsText(v), "`", "\u02cb")
		switch {
		case text == "":
			return ""
		case strings.Contains(text, "\n"):
			return "```\n" + text + "\n```"
		}
		return "`" + text + "`"
	},
	// ts writes a Unix time as a Discord timestamp, which each reader sees in
	// their own time zone. A style may come before the value: R (the default),
	// f, F, t, T, d or D.
	"ts": func(first any, rest ...any) (string, error) {
		style, v := "R", first
		switch len(rest) {
		case 0:
		case 1:
			style, v = AsText(first), rest[0]
		default:
			return "", fmt.Errorf("ts takes a style and a time, not %d values", len(rest)+1)
		}
		seconds, ok := ToFloat(v)
		if !ok {
			return "", nil
		}
		return DiscordTimestamp(seconds, style), nil
	},
	// formatTime writes a Unix time in the Timezone setting, in a Go layout.
	"formatTime": func(layout string, v any) string {
		seconds, ok := ToFloat(v)
		if !ok {
			return ""
		}
		return time.Unix(int64(seconds), 0).In(DisplayZone()).Format(layout)
	},
	// footer is the line Discord messages without a template end with.
	"footer": func() string { return Footer },
}

// Trunc cuts text to n characters, the last one an ellipsis.
func Trunc(n int, v any) string {
	r := []rune(AsText(v))
	if len(r) <= max(n, 0) {
		return string(r)
	}
	return string(r[:max(n-1, 0)]) + "…"
}

// MapText copies m with change made to each of its texts.
func MapText(m APMessage, change func(string) string) APMessage {
	out := APMessage{}
	for key, value := range m {
		if text, ok := value.(string); ok {
			value = change(text)
		}
		out[key] = value
	}
	return out
}

// AsText is a value as a template prints it, "" for a missing one.
func AsText(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func DiscordTimestamp(seconds float64, style string) string {
	return fmt.Sprintf("<t:%d:%s>", int64(math.Floor(seconds)), style)
}

// DisplayZone is the Timezone setting, UTC when unset. Loading the config checks
// that it can be loaded.
func DisplayZone() *time.Location {
	name := Settings.Timezone
	if zone, ok := zones.Load(name); ok {
		return zone.(*time.Location)
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		zone = time.UTC
	}
	zones.Store(name, zone)
	return zone
}

// ZoneName is the IANA name of DisplayZone, UTC when the Timezone setting is
// unset.
func ZoneName() string {
	return DisplayZone().String()
}

// Loaded time zones by name.
var zones sync.Map

// receivedAt is the time a message was received as ISO 8601 text, "" if the
// message has none.
func receivedAt(unixMilli int64) string {
	if unixMilli == 0 {
		return ""
	}
	return time.UnixMilli(unixMilli).In(DisplayZone()).Format(time.RFC3339)
}

type templateKey struct{ name, text string }

// The templates that RenderTemplate has filled, so that each is parsed once.
var usedTemplates sync.Map

// ForgetTemplates drops them: another config is there, which may have others.
func ForgetTemplates() { usedTemplates.Clear() }

func ParseTemplate(name, text string) (*template.Template, error) {
	return template.New(name).Funcs(templateFuncs).Parse(text)
}

// RenderTemplate fills a receiver's template with a message.
func RenderTemplate(name, text string, data any) (string, error) {
	key := templateKey{name, text}
	used, ok := usedTemplates.Load(key)
	if !ok {
		parsed, err := ParseTemplate(name, text)
		if err != nil {
			return "", err
		}
		used = parsed
		usedTemplates.Store(key, parsed)
	}
	var out strings.Builder
	if err := used.(*template.Template).Execute(&out, data); err != nil {
		return "", err
	}
	return out.String(), nil
}
