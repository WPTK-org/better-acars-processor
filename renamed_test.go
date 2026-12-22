package main

import (
	"slices"
	"strings"
	"testing"
)

// Renamed fields are sent under both names, and a list naming the old one still
// works, for one release.
func TestRenamedFieldsKeepTheirOldNames(t *testing.T) {
	useConfig(t, Config{})
	p := ACARSProcessorPrefix
	for kind, m := range map[string]APMessage{
		"acars": decodeACARS(t, `{"level":-12.5}`).Prepare(),
		"vdlm2": decodeVDLM2(t, `{"vdl2":{"sig_level":-12.5}}`).Prepare(),
	} {
		if m[p+"SignalLeveldB"] != -12.5 || m[p+"SignalLeveldBm"] != -12.5 {
			t.Errorf("%s: %v, %v", kind, m[p+"SignalLeveldB"], m[p+"SignalLeveldBm"])
		}
	}

	body := `{"aircraft":[{"r":"N00001","gs":250,"nic":8,"rc":186}]}`
	tar1090 := annotate(t, Tar1090Annotator{}, body)
	for name, old := range map[string]string{"GroundSpeedKnots": "GsFIXME", "NavigationIntegrityCategory": "NICFIXME", "RadiusOfContainment": "RCFIXME"} {
		if v := tar1090["Tar1090Annotator."+name]; v == nil || tar1090["Tar1090Annotator."+old] != v {
			t.Errorf("%s = %v, %s = %v", name, v, old, tar1090["Tar1090Annotator."+old])
		}
	}
	adsb := annotate(t, ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[{"nav_qnh":1013.2}]}`)
	for _, name := range []string{"NavAltimeterSettingHPa", "NavAltimeterSettinghPa"} {
		if adsb["ADSBExchangeAnnotator.Aircraft.[0]."+name] != 1013.2 {
			t.Errorf("%s = %v", name, adsb["ADSBExchangeAnnotator.Aircraft.[0]."+name])
		}
	}

	// An old name in a list selects the field, under both names.
	m := APMessage{p + "SignalLeveldB": 1.0, p + "SignalLeveldBm": 1.0, p + "Label": "H1"}
	selectFields(m, []string{p + "SignalLeveldBm"})
	if len(m) != 2 || m[p+"SignalLeveldB"] == nil {
		t.Errorf("selected by the old name: %v", m)
	}

	// The lists offered have the new names only.
	for _, fields := range [][]string{ACARSConnectionConfig{}.GetDefaultFields(), VDLM2ConnectionConfig{}.GetDefaultFields(), Tar1090Annotator{}.GetDefaultFields()} {
		for _, old := range renamedFields {
			if slices.Contains(fields, old) {
				t.Errorf("default fields offer %s", old)
			}
		}
	}

	// Discord's list shows a value once.
	sent := discordPayloadOf(t, DiscordReceiver{}, APMessage{p + "SignalLeveldB": 1.0, p + "SignalLeveldBm": 1.0})
	if strings.Contains(sent.Content, "SignalLeveldBm") {
		t.Errorf("content = %q", sent.Content)
	}
}

func TestDefaultFieldsDocHasUnits(t *testing.T) {
	got := readFile(t, "default_fields.md")
	for _, want := range []string{"ACARSProcessor.SignalLeveldB (dB", "Tar1090Annotator.GroundSpeedKnots (knots)", "ACARSProcessor.AircraftDistanceNm (nautical miles)"} {
		if !strings.Contains(got, want) {
			t.Errorf("default_fields.md lacks %q", want)
		}
	}
}
