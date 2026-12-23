package config

import (
	"fmt"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// LLMBlock is one LLM filter or annotator of a config.
type LLMBlock struct {
	// Where it is, such as "step 1 Filter.LLM".
	Where    string
	Endpoint core.LLMEndpoint
}

// LLMBlocks lists the LLM filters and annotators that name a model.
func LLMBlocks(c Config) (blocks []LLMBlock) {
	add := func(step int, kind string, e core.LLMEndpoint) {
		if e.Model != "" {
			blocks = append(blocks, LLMBlock{fmt.Sprintf("step %d %s.LLM", step+1, kind), e})
		}
	}
	for i, step := range c.Steps {
		add(i, "Filter", step.Filter.LLM.LLMEndpoint)
		add(i, "Annotate", step.Annotate.LLM.LLMEndpoint)
	}
	return blocks
}
