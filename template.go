package main

import (
	"encoding/json"
	"strings"
	"sync"
	"text/template"
)

// The functions receiver templates have on top of the built-in ones.
var templateFuncs = template.FuncMap{
	// json writes a value as JSON, quotes and escapes included.
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}

type templateKey struct{ name, text string }

// Parsed templates, so that each is parsed once. Loading the config parses
// them all.
var parsedTemplates sync.Map

func parseTemplate(name, text string) (*template.Template, error) {
	key := templateKey{name, text}
	if parsed, ok := parsedTemplates.Load(key); ok {
		return parsed.(*template.Template), nil
	}
	parsed, err := template.New(name).Funcs(templateFuncs).Parse(text)
	if err != nil {
		return nil, err
	}
	parsedTemplates.Store(key, parsed)
	return parsed, nil
}

// renderTemplate fills a receiver's template with a message.
func renderTemplate(name, text string, data any) (string, error) {
	parsed, err := parseTemplate(name, text)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if err := parsed.Execute(&out, data); err != nil {
		return "", err
	}
	return out.String(), nil
}
