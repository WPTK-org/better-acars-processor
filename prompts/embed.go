// Package prompts holds what the language models are told.
package prompts

import _ "embed"

var (
	//go:embed annotate.md
	Annotate string
	//go:embed annotate_reply.md
	AnnotateReply string
	//go:embed filter.md
	Filter string
	//go:embed filter_reply.md
	FilterReply string
)
