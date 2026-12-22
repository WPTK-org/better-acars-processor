package config

import "reflect"

// PipelineStep is a step and the kinds of work it has.
type PipelineStep struct {
	ProcessingStep
	Filters, Annotates, Sends bool
}

func StepKinds(s ProcessingStep) PipelineStep {
	return PipelineStep{
		ProcessingStep: s,
		Filters:        !reflect.ValueOf(s.Filter).IsZero(),
		Annotates:      !reflect.ValueOf(s.Annotate).IsZero(),
		Sends:          !reflect.ValueOf(s.Send).IsZero(),
	}
}
