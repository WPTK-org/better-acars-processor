package filters_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestSquawkAndEmergencyStatus(t *testing.T) {
	m := core.APMessage{"Tar1090Annotator.Squawk": "7700", "Tar1090Annotator.Emergency": "general"}
	adsbx := core.APMessage{"ADSBExchangeAnnotator.Aircraft.[0].Squawk": "1200", "ADSBExchangeAnnotator.Aircraft.[0].Emergency": "none"}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"squawk listed":   {Filter: filters.BuiltinFilter{Squawks: []string{"7500", "7700"}}, M: m, Want: false},
		"squawk other":    {Filter: filters.BuiltinFilter{Squawks: []string{"7700"}}, M: adsbx, Want: true},
		"status listed":   {Filter: filters.BuiltinFilter{EmergencyStatus: []string{"General"}}, M: m, Want: false},
		"status other":    {Filter: filters.BuiltinFilter{EmergencyStatus: []string{"nordo"}}, M: m, Want: true},
		"status none":     {Filter: filters.BuiltinFilter{EmergencyStatus: []string{"none"}}, M: adsbx, Want: false},
		"squawk unknown":  {Filter: filters.BuiltinFilter{Squawks: []string{"7700"}}, M: core.APMessage{}, Want: false},
		"unknown, strict": {Filter: filters.BuiltinFilter{EmergencyStatus: []string{"nordo"}, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
	for name, f := range map[string]filters.BuiltinFilter{
		"squawk": {Squawks: []string{"7800"}}, "not octal digits": {Squawks: []string{"77"}},
		"status": {EmergencyStatus: []string{"fire"}},
	} {
		if len(filters.CheckFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDiscordHighlightsAnEmergency(t *testing.T) {
	m := core.APMessage{"Tar1090Annotator.Squawk": "7700", core.ACARSProcessorPrefix + "MessageText": "made up <@&999>"}
	d := receivers.DiscordReceiver{Embed: true, HighlightEmergency: true, EmergencyRoleID: "123456"}
	got := testutil.DiscordPayloadOf(t, d, m)
	if got.Embeds[0].Color != receivers.DiscordRed || !strings.HasPrefix(got.Content, "<@&123456>") {
		t.Errorf("colour %d, content %q", got.Embeds[0].Color, got.Content)
	}
	// Only the configured role may be pinged.
	if len(got.AllowedMentions.Parse) != 0 || len(got.AllowedMentions.Roles) != 1 || got.AllowedMentions.Roles[0] != "123456" {
		t.Errorf("mentions = %+v", got.AllowedMentions)
	}
	for name, c := range map[string]struct {
		d receivers.DiscordReceiver
		m core.APMessage
	}{
		"no emergency": {d, core.APMessage{"Tar1090Annotator.Squawk": "1200"}},
		"not asked":    {receivers.DiscordReceiver{Embed: true}, m},
	} {
		got := testutil.DiscordPayloadOf(t, c.d, c.m)
		if got.Embeds[0].Color == receivers.DiscordRed || strings.Contains(got.Content, "<@&123456>") || len(got.AllowedMentions.Roles) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	d.EmergencyRoleID = "@everyone"
	if len(d.Info().Problems) == 0 {
		t.Error("a role that is not a number was accepted")
	}
}
