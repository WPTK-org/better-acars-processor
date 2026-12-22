package receivers

import (
	"slices"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Everything here is made up.
func TestMaskOwners(t *testing.T) {
	const text = "ACARSProcessor.MessageText"
	for name, c := range map[string]struct {
		names           []string
		field, in, want string
	}{
		"dotted ending":  {[]string{"Zebulon Quarry L.L.C."}, text, "FOR ZEBULON QUARRY OK", "FOR [redacted] OK"},
		"commas":         {[]string{"Vantablack, Inc.,"}, text, "FOR VANTABLACK OK", "FOR [redacted] OK"},
		"overlapping":    {[]string{"Zed Smith", "Smith Aviation"}, text, "BY ZED SMITH AVIATION OK", "BY [redacted] OK"},
		"twice together": {[]string{"Zebulon"}, text, "ZEBULON ZEBULON OK", "[redacted] [redacted] OK"},
		"inside a word":  {[]string{"Zed"}, text, "AMAZED OK", "AMAZED OK"},
		"a link":         {[]string{"Zebulon Quarry"}, "ACARSProcessor.ImageLink", "https://example.invalid/n1-zebulon-quarry-jet", ""},
		"another link":   {[]string{"Zebulon Quarry"}, "ACARSProcessor.PhotosLink", "https://example.invalid/n1", "https://example.invalid/n1"},
	} {
		m := core.APMessage{c.field: c.in}
		maskOwners(m, c.names)
		if m[c.field] != c.want {
			t.Errorf("%s: %q, want %q", name, m[c.field], c.want)
		}
	}
}

// The names are shared by every receiver of a step, some at the same time.
func TestMaskOwnersLeavesTheNames(t *testing.T) {
	names := append(make([]string, 0, 8), "Zebulon")
	maskOwners(core.APMessage{"FAAAnnotator.Owner": "Vantablack"}, names)
	if spare := names[:cap(names)]; slices.Contains(spare, "Vantablack") {
		t.Errorf("the slice was written to: %q", spare)
	}
}
