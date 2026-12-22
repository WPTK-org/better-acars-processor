package main

import "slices"

// knownFields lists every field a message can have, under its current name.
func knownFields() []string {
	names := slices.Concat(
		ACARSConnectionConfig{}.GetDefaultFields(),
		VDLM2ConnectionConfig{}.GetDefaultFields(),
	)
	for _, a := range (&AnnotateStep{}).modules() {
		names = append(names, a.GetDefaultFields()...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// sampleMessage has every known field, each with a value of its type.
func sampleMessage() APMessage {
	m := MergeAPMessages(ACARSMessage{}.allFields(), VDLM2Message{}.allFields())
	for _, a := range (&AnnotateStep{}).modules() {
		for _, sample := range a.samples() {
			MergeAPMessages(m, FormatAsAPMessage(sample, a.Name()))
		}
	}
	// A list is also known by its own name.
	for _, name := range knownFields() {
		if _, ok := m[name]; !ok {
			m[name] = ""
		}
	}
	addOldNames(m)
	return m
}
