package main

import (
	"slices"
	"testing"
)

func TestUnsetVariablesAreReported(t *testing.T) {
	t.Setenv("BAP_SET", "x")
	t.Setenv("BAP_EMPTY", "")
	got := unsetVariables(`a: ${BAP_UNSET_ONE}
# b: ${BAP_IN_A_COMMENT}
c: ${BAP_SET} ${BAP_EMPTY} ${BAP_DEFAULTED:-y} $${BAP_ESCAPED}
d: "^x$" # ${BAP_AFTER_A_COMMENT}
e: "#${BAP_UNSET_TWO}"
`)
	want := []string{
		"line 1: ${BAP_UNSET_ONE} is not set, so it is replaced with nothing",
		"line 5: ${BAP_UNSET_TWO} is not set, so it is replaced with nothing",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLoadConfigWarnsAboutUnsetVariables(t *testing.T) {
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = writeConfig(t, "Steps:\n  - Send: {Discord: {URL: \"${BAP_UNSET_URL}\"}}\n")
	warnings, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !containing(warnings, "line 2: ${BAP_UNSET_URL}") {
		t.Errorf("warnings = %q", warnings)
	}
}
