package annotators_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestGroundStation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stations.csv")
	if err := os.WriteFile(path, []byte("\ufeffaddress,name\n# mine\n10a1b2, \"Made Up, North\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, s := annotators.GroundStationAnnotator{File: path}, core.NewStore()
	if problems := a.Info().Problems; len(problems) != 0 {
		t.Fatal(problems)
	}
	// As a decoded message has them.
	v := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"addr":"ABC123","type":"Aircraft"},"dst":{"addr":"10A1B2","type":"Ground station"},"acars":{"label":"H1"}}}}`)
	got, err := a.Annotate(s, v.Prepare())
	if err != nil || got[a.Name()+".Name"] != "Made Up, North" || got[core.ACARSProcessorPrefix+"GroundStationName"] != "Made Up, North" ||
		got[a.Name()+".Address"] != "10A1B2" {
		t.Errorf("%v %v", got[a.Name()+".Name"], err)
	}
	for _, m := range []core.APMessage{
		{"VDLM2Message.VDL2.AVLC.Destination.Address": "10A1B2", "VDLM2Message.VDL2.AVLC.Destination.Type": "Aircraft"},
		{"VDLM2Message.VDL2.AVLC.Destination.Address": "000000", "VDLM2Message.VDL2.AVLC.Destination.Type": "Ground station"},
		{},
	} {
		if got, _ := a.Annotate(s, m); got[a.Name()+".Name"] != nil {
			t.Error(got)
		}
	}
}

func TestGroundStationBadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stations.csv")
	if err := os.WriteFile(path, []byte("10A1B2,Fine\nnot an address,x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	problems := annotators.GroundStationAnnotator{File: path}.Info().Problems
	if len(problems) != 1 || !strings.Contains(problems[0].Error(), "line 2") {
		t.Error(problems)
	}
	// Missing is not fatal: nothing is named until the next start.
	a := annotators.GroundStationAnnotator{File: path + ".missing"}
	if problems := a.Info().Problems; len(problems) != 0 {
		t.Error(problems)
	}
	if got := a.Stations(core.NewStore()); len(got) != 0 {
		t.Error(got)
	}
}
