package main

import "reflect"

// pipelineStep is a step and the kinds of work it has.
type pipelineStep struct {
	ProcessingStep
	filters, annotates, sends bool
}

func stepKinds(s ProcessingStep) pipelineStep {
	return pipelineStep{
		ProcessingStep: s,
		filters:        !reflect.ValueOf(s.Filter).IsZero(),
		annotates:      !reflect.ValueOf(s.Annotate).IsZero(),
		sends:          !reflect.ValueOf(s.Send).IsZero(),
	}
}
