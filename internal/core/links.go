package core

const (
	FlightAwareRoot          = "https://flightaware.com/live/flight/"
	FlightAwarePhotos        = "https://www.flightaware.com/photos/aircraft/"
	GoogleTranslateLink      = "https://translate.google.com/?sl=auto&tl=en&text=%s&op=translate"
	ACARSDramaTailNumberLink = "https://live.acarsdrama.com/tags/%s"
)

// WebhookUserAgent is what the program's requests say they come from. main puts
// the version of the build in it.
var WebhookUserAgent = UserAgent("dev")

// UserAgent names the program and its version, with an address where the
// owner of a service can find out what it is and whom to ask. planespotters.net
// asks for one.
func UserAgent(version string) string {
	return "better-acars-processor/" + version + " (+https://github.com/WPTK-org/better-acars-processor)"
}
