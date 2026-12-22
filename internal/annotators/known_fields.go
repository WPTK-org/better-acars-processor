package annotators

import (
	"slices"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// KnownFields lists every field a message can have, under its current name.
func KnownFields() []string {
	names := slices.Concat(
		core.ACARSConnectionConfig{}.GetDefaultFields(),
		core.VDLM2ConnectionConfig{}.GetDefaultFields(),
	)
	for _, a := range (&AnnotateStep{}).Modules() {
		names = append(names, a.GetDefaultFields()...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// SampleMessage has every known field, each with a value of its type.
func SampleMessage() core.APMessage {
	m := core.MergeAPMessages(core.ACARSMessage{}.AllFields(), core.VDLM2Message{}.AllFields())
	for _, a := range (&AnnotateStep{}).Modules() {
		for _, sample := range a.Samples() {
			core.MergeAPMessages(m, core.FormatAsAPMessage(sample, a.Name()))
		}
	}
	// A list is also known by its own name.
	for _, name := range KnownFields() {
		if _, ok := m[name]; !ok {
			m[name] = ""
		}
	}
	core.AddOldNames(m)
	return m
}
