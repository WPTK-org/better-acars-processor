package core

import (
	"slices"
	"strings"
)

// IntakeConfig decides which received messages are kept. It is applied before
// a message is saved or processed.
type IntakeConfig struct {
	// Messages with one of these ACARS labels are dropped. Unset means _d, Q0 and SQ, which carry no content. An empty list ([]) drops no labels.
	DropLabels []string `json:",omitempty" jsonschema:"example=_d,example=Q0,example=SQ" default:"[_d,Q0,SQ]"`
	// Drop ACARS messages with no text, before they are saved. Frames kept for their CPDLC, ADS-C, XID or X.25 data are not affected.
	DropBlankText bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Drop blocks the decoder received out of sequence, such as the last block of a message when an earlier one was missed. When kept (the default) they are marked partial.
	DropOutOfSequence bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep parts of longer messages as well as whole messages, and mark them as partial. A partial message holds only some of the text, so it can affect filter results: a filter that looks for words can miss them, and one that compares messages can treat the parts and the whole differently. Off by default.
	KeepPartialBlocks bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep blocks the decoder reports as repeats of a block already received.
	KeepDuplicateBlocks bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep VDLM2 frames without ACARS text that carry decoded CPDLC or ADS-C.
	KeepCPDLC bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep CPDLC messages whose whole content is WILCO or ROGER. While this is off they are dropped as soon as they arrive, so they are not saved, filtered or sent; a reply that says anything more is always kept. Turn it on to see which ground instruction an aircraft accepted: with the Airframes annotator, such a reply gets the instruction it answers, if Airframes heard it in the 5 minutes before. That instruction is never sent to a public receiver. Leave it off otherwise, as on its own the reply only says that something was acknowledged. Off is recommended.
	KeepCPDLCAcknowledgments bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// For feeds that send no block status (assstat or reassembly): hold each block this many seconds and keep only its longest copy. 0, the default, is off. Messages with a status, or without a tail code and message number, do not wait.
	WaitForLongestSeconds int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=60" default:"0"`
	// Keep VDLM2 XID frames (link setup and handoff).
	KeepXID bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep other VDLM2 X.25 frames without ACARS text.
	KeepX25 bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

var defaultDropLabels = []string{"_d", "Q0", "SQ"}

// DropReason says why a message is not kept, or returns "" to keep it.
func (c IntakeConfig) DropReason(kind, status, label, text string, partial bool) string {
	switch {
	case kind == "":
		return "link control frame"
	case kind == KindACARS && label == "" && strings.TrimSpace(text) == "":
		return "no label and no text"
	case (kind == KindCPDLC || kind == KindADSC) && !c.KeepCPDLC,
		kind == kindXID && !c.KeepXID,
		kind == kindX25 && !c.KeepX25:
		return kind + " frame without ACARS text"
	}
	switch status {
	case "duplicate":
		if !c.KeepDuplicateBlocks {
			return "duplicate block"
		}
	case outOfSequence:
		if c.DropOutOfSequence {
			return "block out of sequence"
		}
	default:
		if partial && !c.KeepPartialBlocks {
			return "part of a longer message"
		}
	}
	if c.DropBlankText && kind == KindACARS && strings.TrimSpace(text) == "" {
		return "blank text"
	}
	labels := c.DropLabels
	if labels == nil {
		labels = defaultDropLabels
	}
	label = NormalLabel(label)
	if slices.ContainsFunc(labels, func(l string) bool { return NormalLabel(l) == label }) {
		return "label " + label
	}
	return ""
}

// NormalLabel spells _d one way: some decoders write its DEL character as it
// is.
func NormalLabel(label string) string {
	if label == "_\x7f" {
		return "_d"
	}
	return label
}
