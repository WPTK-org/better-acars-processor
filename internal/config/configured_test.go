package config_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A block without its required fields is not used, and is reported once.
func TestPartialBlocksAreOff(t *testing.T) {
	c, warnings := testutil.LoadWarnings(t, `
Steps:
  - Annotate:
      Tar1090: {ReferenceGeolocation: "1,1"}
      ADSB: {ReferenceGeolocation: "1,1"}
    Send:
      Discord: {Embed: true}
      Webhook: {Method: POST}
      Mastodon: {Server: "http://example.invalid/"}
      NewRelic: {CustomEventType: a}
`)
	step := c.Steps[0]
	for _, m := range []core.Module{
		step.Annotate.Tar1090, step.Annotate.ADSB, step.Send.Discord,
		step.Send.Webhook, step.Send.Mastodon, step.Send.NewRelic,
	} {
		if m.Configured() {
			t.Errorf("%T is in use", m)
		}
	}
	for _, want := range []string{
		"step 1: Tar1090 is not used: URL is not set",
		"step 1: ADSB is not used: APIKey is not set",
		"step 1: Discord is not used: URL is not set",
		"step 1: Webhook is not used: URL is not set",
		"step 1: Mastodon is not used: AccessToken is not set",
		"step 1: NewRelic is not used: APIKey is not set",
		"no receiver",
	} {
		if !testutil.Containing(warnings, want) {
			t.Errorf("warnings %q lack %q", warnings, want)
		}
	}
}
