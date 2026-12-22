package annotators

import (
	"reflect"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// LabelAnnotator says what a message's label is for.
type LabelAnnotator struct {
	// Add LabelDescription to messages whose label is known.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"true"`
	// Your own descriptions by label, which add to or replace the built-in ones.
	Descriptions map[string]string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

type labelFields struct {
	LabelDescription string `ap:"LabelDescription"`
}

func (a LabelAnnotator) Name() string { return reflect.TypeOf(a).Name() }

func (a LabelAnnotator) Configured() bool { return a.Enabled }

func (a LabelAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{Block: "Label", Required: []string{"Enabled"}, Fields: []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}}}
}

func (a LabelAnnotator) Samples() []any { return []any{labelFields{}} }

func (a LabelAnnotator) GetDefaultFields() []string { return core.FieldNames(a.Name(), a.Samples()...) }

func (a LabelAnnotator) Annotate(_ *core.Store, m core.APMessage) (core.APMessage, error) {
	label := core.GetAPMessageCommonFieldAsString(m, "Label")
	description, ok := a.Descriptions[label]
	if !ok {
		if description, ok = a.Descriptions[core.NormalLabel(label)]; !ok {
			description, ok = core.LabelDescriptions[core.NormalLabel(label)]
		}
	}
	if !ok {
		return core.APMessage{}, nil
	}
	added := core.FormatAsAPMessage(labelFields{description}, a.Name())
	core.SelectFields(added, a.SelectedFields)
	return added, nil
}
