package receivers_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The gradient uses the colours the config lists, spread over 1 to 100.
func TestDiscordGradientSteps(t *testing.T) {
	green, yellow, red := core.Color{R: 0, G: 255, B: 0}, core.Color{R: 255, G: 255, B: 0}, core.Color{R: 255, G: 0, B: 0}
	for name, tc := range map[string]struct {
		steps []core.Color
		value float64
		want  int
	}{
		"first":    {[]core.Color{green, yellow, red}, 1, 0x00ff00},
		"last":     {[]core.Color{green, yellow, red}, 100, 0xff0000},
		"past it":  {[]core.Color{green, yellow, red}, 5000, 0xff0000},
		"between":  {[]core.Color{{R: 0, G: 0, B: 0}, {R: 99, G: 198, B: 0}}, 34, 0x214200},
		"one step": {[]core.Color{yellow}, 73, 0xffff00},
	} {
		d := receivers.DiscordReceiver{Embed: true, EmbedColorGradientField: "x", EmbedColorGradientSteps: tc.steps}
		if got := testutil.DiscordPayloadOf(t, d, core.APMessage{"x": tc.value}).Embeds[0].Color; got != tc.want {
			t.Errorf("%s: %06x, want %06x", name, got, tc.want)
		}
	}
}

// Without steps of its own the built-in gradient stays, also after loading.
func TestDiscordBuiltInGradientStays(t *testing.T) {
	c, _ := testutil.LoadWarnings(t, `
Steps:
  - Send:
      Discord: {URL: "https://discord.com/api/webhooks/1/made-up", Embed: true, EmbedColorGradientField: x}
`)
	d := c.Steps[0].Send.Discord
	if len(d.EmbedColorGradientSteps) != 0 {
		t.Fatalf("steps %v", d.EmbedColorGradientSteps)
	}
	for value, want := range map[float64]int{1: 0x648fff, 26: 0x785ef0, 51: 0xffb000, 76: 0xfe6100} {
		if got := testutil.DiscordPayloadOf(t, d, core.APMessage{"x": value}).Embeds[0].Color; got != want {
			t.Errorf("%v: %06x, want %06x", value, got, want)
		}
	}
}
