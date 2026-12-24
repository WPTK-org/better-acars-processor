package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Renamed fields are sent under both names, and a list naming the old one still
// works, until 4.0.
func TestRenamedFieldsKeepTheirOldNames(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	p := core.ACARSProcessorPrefix
	for kind, m := range map[string]core.APMessage{
		"acars": testutil.DecodeACARS(t, `{"level":-12.5}`).Prepare(),
		"vdlm2": testutil.DecodeVDLM2(t, `{"vdl2":{"sig_level":-12.5}}`).Prepare(),
	} {
		if m[p+"SignalLeveldB"] != -12.5 || m[p+"SignalLeveldBm"] != -12.5 {
			t.Errorf("%s: %v, %v", kind, m[p+"SignalLeveldB"], m[p+"SignalLeveldBm"])
		}
		if kind == "acars" && (m["ACARSMessage.SignaldB"] != -12.5 || m["ACARSMessage.SignaldBm"] != -12.5) {
			t.Errorf("%s: SignaldB %v, SignaldBm %v", kind, m["ACARSMessage.SignaldB"], m["ACARSMessage.SignaldBm"])
		}
	}

	body := `{"aircraft":[{"r":"N00001","gs":250,"nic":8,"rc":186}]}`
	tar1090 := testutil.Annotate(t, annotators.Tar1090Annotator{}, body)
	for name, old := range map[string]string{"GroundSpeedKnots": "GsFIXME", "NavigationIntegrityCategory": "NICFIXME", "RadiusOfContainment": "RCFIXME"} {
		if v := tar1090["Tar1090Annotator."+name]; v == nil || tar1090["Tar1090Annotator."+old] != v {
			t.Errorf("%s = %v, %s = %v", name, v, old, tar1090["Tar1090Annotator."+old])
		}
	}
	adsb := testutil.Annotate(t, annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[{"nav_qnh":1013.2}]}`)
	for _, name := range []string{"NavAltimeterSettingHPa", "NavAltimeterSettinghPa"} {
		if adsb["ADSBExchangeAnnotator.Aircraft.[0]."+name] != 1013.2 {
			t.Errorf("%s = %v", name, adsb["ADSBExchangeAnnotator.Aircraft.[0]."+name])
		}
	}

	// The level is in dB below the receiver's full scale, not in dBm, and the
	// altitude is the one selected on the mode control panel.
	level := `{"r":"N00001","rssi":-12.5}`
	list := `{"aircraft":[` + level + `]}`
	provider := annotators.ADSBProvider{Name: annotators.ProviderTar1090, URL: testutil.ServeJSON(t, list).URL}
	for prefix, got := range map[string]core.APMessage{
		"Tar1090Annotator.":                   testutil.Annotate(t, annotators.Tar1090Annotator{}, list),
		"ADSBProvidersAnnotator.":             testutil.Annotate(t, annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{provider}}, list),
		"ADSBExchangeAnnotator.Aircraft.[0].": testutil.Annotate(t, annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[`+level+`]}`),
	} {
		for _, name := range []string{"RSSISignalPowerdB", "RSSISignalPowerdBm"} {
			if got[prefix+name] != -12.5 {
				t.Errorf("%s%s = %v", prefix, name, got[prefix+name])
			}
		}
	}
	mcp := testutil.Annotate(t, annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[{"nav_altitude_mcp":35008}]}`)
	for _, name := range []string{"NavAltitudeMCP", "NacAltitudeMCP"} {
		if mcp["ADSBExchangeAnnotator.Aircraft.[0]."+name] != 35008.0 {
			t.Errorf("%s = %v", name, mcp["ADSBExchangeAnnotator.Aircraft.[0]."+name])
		}
	}

	// An old name in a list selects the field, under both names.
	m := core.APMessage{p + "SignalLeveldB": 1.0, p + "SignalLeveldBm": 1.0, p + "Label": "H1"}
	core.SelectFields(m, []string{p + "SignalLeveldBm"})
	if len(m) != 2 || m[p+"SignalLeveldB"] == nil {
		t.Errorf("selected by the old name: %v", m)
	}

	// The lists offered have the new names only.
	for _, fields := range [][]string{core.ACARSConnectionConfig{}.GetDefaultFields(), core.VDLM2ConnectionConfig{}.GetDefaultFields(), annotators.KnownFields()} {
		for _, old := range core.RenamedFields {
			if slices.Contains(fields, old) {
				t.Errorf("default fields offer %s", old)
			}
		}
	}

	// Discord's list shows a value once.
	sent := testutil.DiscordPayloadOf(t, receivers.DiscordReceiver{}, core.APMessage{p + "SignalLeveldB": 1.0, p + "SignalLeveldBm": 1.0})
	if strings.Contains(sent.Content, "SignalLeveldBm") {
		t.Errorf("content = %q", sent.Content)
	}
}

func TestDefaultFieldsDocHasUnits(t *testing.T) {
	got := testutil.ReadFile(t, testutil.Repo("docs/default_fields.md"))
	for _, want := range []string{"ACARSProcessor.SignalLeveldB (dB", "Tar1090Annotator.GroundSpeedKnots (knots)", "ACARSProcessor.AircraftDistanceNm (nautical miles)"} {
		if !strings.Contains(got, want) {
			t.Errorf("docs/default_fields.md lacks %q", want)
		}
	}
}
