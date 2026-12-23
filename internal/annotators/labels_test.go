package annotators_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestLabelAnnotator(t *testing.T) {
	a := annotators.LabelAnnotator{Enabled: true, Descriptions: map[string]string{"H1": "mine", "ZZ": "made up"}}
	for label, want := range map[string]any{"Q0": "Link test", "H1": "mine", "ZZ": "made up", "_\x7f": "Demand mode, no content", "3K": "Airline defined", "??": nil} {
		added, err := a.Annotate(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "Label": label})
		if err != nil || added[core.ACARSProcessorPrefix+"LabelDescription"] != want || added["LabelAnnotator.LabelDescription"] != want {
			t.Errorf("%q: %v %v", label, added, err)
		}
	}
}
