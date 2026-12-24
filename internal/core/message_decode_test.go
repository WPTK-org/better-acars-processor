package core_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Some decoders send numbers where others send text (B14).
func TestACARSTailAndMessageNumberMayBeNumbers(t *testing.T) {
	m := testutil.DecodeACARS(t, `{"tail":12345,"msgno":7,"label":"H1"}`)
	if m.AircraftTailCode != "12345" || m.MessageNumber != "7" || m.Label != "H1" {
		t.Errorf("tail %q, msgno %q, label %q", m.AircraftTailCode, m.MessageNumber, m.Label)
	}
	m = testutil.DecodeACARS(t, `{"tail":".N00001","msgno":"M01A"}`)
	if m.AircraftTailCode != ".N00001" || m.MessageNumber != "M01A" {
		t.Errorf("tail %q, msgno %q", m.AircraftTailCode, m.MessageNumber)
	}
}

// `ack` is false or a one-letter text, and must flatten and store as text (B38).
func TestAcknowledgeIsText(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for input, want := range map[string]core.Ack{`false`: "false", `true`: "true", `"A"`: "A", `"!"`: "!", `null`: "", `7`: "7"} {
		m := testutil.DecodeACARS(t, `{"label":"H1","ack":`+input+`}`)
		if m.Acknowledge != want {
			t.Errorf("ack %s = %q, want %q", input, m.Acknowledge, want)
		}
		if got := m.Prepare()["ACARSMessage.Acknowledge"]; got != string(want) {
			t.Errorf("flattened ack %s = %v, want %q", input, got, want)
		}
		v := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"ack":`+input+`}}}}`)
		if got := v.Prepare()["VDLM2Message.VDL2.AVLC.ACARS.Acknowledge"]; got != string(want) {
			t.Errorf("flattened VDLM2 ack %s = %v, want %q", input, got, want)
		}
	}
}

// Every kind of field flattens to a usable value.
func TestFlattenEveryKind(t *testing.T) {
	var nilAny struct {
		A any
		B any
		P *int
		I int32
		U uint8
		F float32
		Z complex64
	}
	nilAny.B, nilAny.I, nilAny.U, nilAny.F, nilAny.Z = true, 3, 4, 0.5, 1
	got := core.FormatAsAPMessage(nilAny, "x")
	want := core.APMessage{"x.B": true, "x.I": int64(3), "x.U": uint64(4), "x.F": 0.5, "x.Z": "(1+0i)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

// A frequency that is not exact in binary must not lose a hertz.
func TestFrequencyHzIsRounded(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for mhz, want := range map[float64]int{131.825: 131825000, 131.55: 131550000, 129.125: 129125000, 136.975: 136975000, 130.025: 130025000, 128.003: 128003000} {
		got := core.ACARSMessage{FrequencyMHz: mhz}.Prepare()[core.ACARSProcessorPrefix+"FrequencyHz"]
		if got != want {
			t.Errorf("%v MHz = %v Hz, want %d", mhz, got, want)
		}
	}
}

// A decoded message with no level has none, and one with 0 dB has a level of 0:
// the head says the same as the filters.
func TestDecodedSignalLevelPresence(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	level := core.ACARSProcessorPrefix + "SignalLeveldB"
	for name, c := range map[string]struct {
		m    core.APMessage
		want *float64
	}{
		"ACARS, none":    {testutil.DecodeACARS(t, `{"label":"H1","text":"MADE UP"}`).Prepare(), nil},
		"ACARS, 0":       {testutil.DecodeACARS(t, `{"label":"H1","level":0}`).Prepare(), new(0.0)},
		"ACARS, -12.5":   {testutil.DecodeACARS(t, `{"label":"H1","level":-12.5}`).Prepare(), new(-12.5)},
		"VDLM2, none":    {testutil.DecodeVDLM2(t, `{"vdl2":{"freq":136975000}}`).Prepare(), nil},
		"VDLM2, 0":       {testutil.DecodeVDLM2(t, `{"vdl2":{"sig_level":0}}`).Prepare(), new(0.0)},
		"VDLM2, -30.125": {testutil.DecodeVDLM2(t, `{"vdl2":{"sig_level":-30.125}}`).Prepare(), new(-30.125)},
	} {
		if _, has := c.m[level]; has != (c.want != nil) {
			t.Errorf("%s: the message has the level %t", name, has)
		}
		head := core.HeadOf(c.m, nil, time.Now())
		switch {
		case c.want == nil && head.Level != nil:
			t.Errorf("%s: head level %v, want none", name, *head.Level)
		case c.want != nil && (head.Level == nil || *head.Level != *c.want):
			t.Errorf("%s: head level %v, want %v", name, head.Level, *c.want)
		}
	}
}

// The interface names the block of every message that says enough, also when the
// decoder gave the block a status.
func TestBlockNameWithAStatus(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, status := range []string{"", "complete", "skipped", "out of sequence"} {
		acars := testutil.DecodeACARS(t, `{"tail":"N999ZZ","label":"H1","msgno":"D12C","assstat":"`+status+`","text":"MADE UP"}`)
		vdlm2 := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"type":"Aircraft"},"acars":{"reg":"N999ZZ","label":"H1","msg_num":"D12","msg_num_seq":"C","reassembly":"`+status+`","msg_text":"MADE UP"}}}}`)
		for _, m := range []core.Message{&acars, &vdlm2} {
			summary := m.Summary()
			if head := core.HeadOf(core.NewItem(m).APMessage, &summary, time.Now()); head.BlockID != "N999ZZ/H1/D12C" {
				t.Errorf("%s, status %q: block %q", summary.Source, status, head.BlockID)
			}
		}
	}
}
