package core

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A reply that runs out of time in the middle of an event is not one that is no
// JSON. One whose last event came whole is complete.
func TestStreamCutInTheMiddleOfAnEvent(t *testing.T) {
	read := func(stream string) (llmReply, error) {
		return chatGPTResponses{}.read(io.MultiReader(strings.NewReader(stream), iotest.ErrReader(context.DeadlineExceeded)))
	}
	if _, err := read(`data: {"type":"response.output_te`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the deadline is reported as %q, cause %q", err, CauseOf(err))
	}
	reply, err := read(`data: {"type":"response.output_text.delta","delta":"made up"}` + "\n\n" + `data: {"type":"response.completed"}` + "\n")
	if err != nil || reply.text != "made up" {
		t.Errorf("%q, %v", reply.text, err)
	}
}
