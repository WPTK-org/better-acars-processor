package core_test

import (
	"slices"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestUnsetVariablesAreReported(t *testing.T) {
	t.Setenv("BAP_SET", "x")
	t.Setenv("BAP_EMPTY", "")
	got := core.UnsetVariables(`a: ${BAP_UNSET_ONE}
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
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = testutil.WriteConfig(t, "Steps:\n  - Send: {Discord: {URL: \"${BAP_UNSET_URL}\"}}\n")
	warnings, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !testutil.Containing(warnings, "line 2: ${BAP_UNSET_URL}") {
		t.Errorf("warnings = %q", warnings)
	}
}
