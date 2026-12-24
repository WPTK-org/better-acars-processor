package config_test

import (
	"slices"
	"strings"
	"testing"
)

// A ${ that no variable can be read from is found: its line is named, and
// nothing of what follows it, which can be of a password.
func TestOpenReferenceIsFound(t *testing.T) {
	const want = "a ${ is not followed by the name of a variable and a }: write ${NAME}, or $${ for a ${ that is text, also in a comment"
	for text, line := range map[string]string{
		"a: b\n# write it as ${NAME\nSteps: []\n":              "line 2: ",
		"Steps:\n  - Send: {MQTT: {Password: 'x${Hunter2'}}\n": "line 2: ",
		"a: ${MY ZONE}\n":                          "line 1: ",
		"a: ${ONE:-x}\nb: ${TWO:-\n  y}\nc: ${}\n": "line 4: ",
		"a: $${x\nb: $$${X\n":                      "line 2: ",
		"a: ${ONE:-${TWO:-}}\nb: ${ONE:-${TWO}\n":  "line 2: ",
	} {
		_, _, err := load(t, text)
		if err == nil || err.Error() != "unable to replace environment variables: "+line+want {
			t.Errorf("%q: error %v, want %s", text, err, line+want)
		}
	}
	if _, _, err := load(t, "# $${NAME and ${BAP_TEST_NONE:-a\n# b}\nACARSProcessorSettings: {}\n"); err != nil {
		t.Errorf("a text that can be read: %v", err)
	}
}

// What a config of an older release held is told apart from a typing error.
func TestRemovedKeySaysWhatToUse(t *testing.T) {
	_, warnings, err := load(t, "ACARSProcessorSettings:\n  EnableProfiling: true\n")
	want := "line 2: ACARSProcessorSettings.EnableProfiling was removed in v2.0.2 and is ignored: start the program with -profile-port and a port instead"
	if err != nil || !slices.Contains(warnings, want) {
		t.Errorf("error %v, warnings %q", err, warnings)
	}
}

// Without a database there is nothing to keep for longer.
func TestDigestWithoutADatabase(t *testing.T) {
	_, _, err := load(t, "Digest:\n  Schedule: weekly\n  Send: {Discord: {URL: 'https://hooks.invalid/x'}}\n")
	if err == nil || !strings.Contains(err.Error(), "digest: Database must be Enabled") || strings.Contains(err.Error(), "RetentionDays") {
		t.Errorf("error %v", err)
	}
}
