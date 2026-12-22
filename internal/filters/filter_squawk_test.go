package main

import (
	"strings"
	"testing"
)

func TestSquawkAndEmergencyStatus(t *testing.T) {
	m := APMessage{"Tar1090Annotator.Squawk": "7700", "Tar1090Annotator.Emergency": "general"}
	adsbx := APMessage{"ADSBExchangeAnnotator.Aircraft.[0].Squawk": "1200", "ADSBExchangeAnnotator.Aircraft.[0].Emergency": "none"}
	checkFilters(t, map[string]filterCase{
		"squawk listed":   {BuiltinFilter{Squawks: []string{"7500", "7700"}}, m, false},
		"squawk other":    {BuiltinFilter{Squawks: []string{"7700"}}, adsbx, true},
		"status listed":   {BuiltinFilter{EmergencyStatus: []string{"General"}}, m, false},
		"status other":    {BuiltinFilter{EmergencyStatus: []string{"nordo"}}, m, true},
		"status none":     {BuiltinFilter{EmergencyStatus: []string{"none"}}, adsbx, false},
		"squawk unknown":  {BuiltinFilter{Squawks: []string{"7700"}}, APMessage{}, false},
		"unknown, strict": {BuiltinFilter{EmergencyStatus: []string{"nordo"}, FilterOnFailure: true}, APMessage{}, true},
	})
	for name, f := range map[string]BuiltinFilter{
		"squawk": {Squawks: []string{"7800"}}, "not octal digits": {Squawks: []string{"77"}},
		"status": {EmergencyStatus: []string{"fire"}},
	} {
		if len(checkFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDiscordHighlightsAnEmergency(t *testing.T) {
	m := APMessage{"Tar1090Annotator.Squawk": "7700", ACARSProcessorPrefix + "MessageText": "made up <@&999>"}
	d := DiscordReceiver{Embed: true, HighlightEmergency: true, EmergencyRoleID: "123456"}
	got := discordPayloadOf(t, d, m)
	if got.Embeds[0].Color != discordRed || !strings.HasPrefix(got.Content, "<@&123456>") {
		t.Errorf("colour %d, content %q", got.Embeds[0].Color, got.Content)
	}
	// Only the configured role may be pinged.
	if len(got.AllowedMentions.Parse) != 0 || len(got.AllowedMentions.Roles) != 1 || got.AllowedMentions.Roles[0] != "123456" {
		t.Errorf("mentions = %+v", got.AllowedMentions)
	}
	for name, c := range map[string]struct {
		d DiscordReceiver
		m APMessage
	}{
		"no emergency": {d, APMessage{"Tar1090Annotator.Squawk": "1200"}},
		"not asked":    {DiscordReceiver{Embed: true}, m},
	} {
		got := discordPayloadOf(t, c.d, c.m)
		if got.Embeds[0].Color == discordRed || strings.Contains(got.Content, "<@&123456>") || len(got.AllowedMentions.Roles) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	d.EmergencyRoleID = "@everyone"
	if len(d.info().problems) == 0 {
		t.Error("a role that is not a number was accepted")
	}
}
