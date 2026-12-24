package app_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// decodeAndKeep reports whether intake would queue the line.
func decodeAndKeep(t *testing.T, c core.IntakeConfig, data string) (kept, partial bool) {
	t.Helper()
	message, err := app.DecodeLine([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	switch m := message.(type) {
	case *core.ACARSMessage:
		return c.DropReason(m.Kind, m.ASSStatus, m.Label, m.MessageText, m.Partial) == "", m.Partial
	case *core.VDLM2Message:
		acars := m.VDL2.AVLC.ACARS
		return c.DropReason(m.Kind, acars.ReassemblyStatus, acars.Label, acars.MessageText, m.Partial) == "", m.Partial
	}
	t.Fatalf("%T", message)
	return false, false
}

type intakeCase struct {
	data    string
	keep    func(*core.IntakeConfig) // nil: kept by default, else the setting that keeps it
	partial bool
}

func checkIntake(t *testing.T, cases map[string]intakeCase) {
	t.Helper()
	for name, c := range cases {
		kept, partial := decodeAndKeep(t, core.IntakeConfig{}, c.data)
		if kept != (c.keep == nil) || partial != c.partial {
			t.Errorf("%s: kept %t, partial %t by default", name, kept, partial)
		}
		if c.keep != nil {
			var config core.IntakeConfig
			c.keep(&config)
			if kept, _ := decodeAndKeep(t, config, c.data); !kept {
				t.Errorf("%s: not kept with its setting", name)
			}
		}
	}
}

// Frames without ACARS text are sorted by kind (D1).
func TestIntakeFramesWithoutACARS(t *testing.T) {
	frame := func(avlc string) string { return `{"vdl2":{"avlc":{` + avlc + `}}}` }
	keepCPDLC := func(c *core.IntakeConfig) { c.KeepCPDLC = true }
	checkIntake(t, map[string]intakeCase{
		"CPDLC": {frame(`"x25":{"cpdlc":{}}`), keepCPDLC, false},
		"ADS-C": {frame(`"x25":{"adsc":{}}`), keepCPDLC, false},
		"XID":   {frame(`"xid":{}`), func(c *core.IntakeConfig) { c.KeepXID = true }, false},
		"X25":   {frame(`"x25":{}`), func(c *core.IntakeConfig) { c.KeepX25 = true }, false},
		"ACARS": {frame(`"acars":{"label":"H1"}`), nil, false},
	})
	if kept, _ := decodeAndKeep(t, core.IntakeConfig{KeepCPDLC: true, KeepXID: true, KeepX25: true}, frame(`"frame_type":"S"`)); kept {
		t.Error("a link control frame was kept")
	}
}

func TestIntakeDropsLabels(t *testing.T) {
	acars := func(label string) []byte { return []byte(`{"label":"` + label + `"}`) }
	for name, c := range map[string]struct {
		list    []string
		label   string
		dropped bool
	}{
		"default _d":       {nil, "_d", true},
		"default Q0":       {nil, "Q0", true},
		"default SQ":       {nil, "SQ", true},
		"DEL form of _d":   {nil, `_\u007f`, true},
		"default keeps H1": {nil, "H1", false},
		"empty list":       {[]string{}, "_d", false},
		"own list":         {[]string{"H1"}, "H1", true},
		"own list only":    {[]string{"H1"}, "Q0", false},
		"listed _d":        {[]string{"_d"}, `_\u007f`, true},
		"listed DEL form":  {[]string{"_\x7f"}, "_d", true},
		"DEL form of both": {[]string{"_\x7f"}, `_\u007f`, true},
	} {
		message, err := app.DecodeLine(acars(c.label))
		if err != nil {
			t.Fatal(err)
		}
		m := message.(*core.ACARSMessage)
		got := core.IntakeConfig{DropLabels: c.list}.DropReason(m.Kind, m.ASSStatus, m.Label, m.MessageText, m.Partial)
		if (got != "") != c.dropped {
			t.Errorf("%s: reason %q", name, got)
		}
	}
}

// Dropped messages are counted, and never stored or queued.
func TestIngestDropsBeforeTheDatabase(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	core.Settings.Database.Enabled = true
	q := app.NewMessageQueue(10)
	before := app.DroppedMessages.Total()
	input := line(madeUpACARS, "KEPT") + strings.Replace(line(madeUpACARS, "DROPPED"), "H1", "Q0", 1)
	app.ReadStdin(strings.NewReader(input), q)
	var rows int64
	core.DB.Model(&core.ACARSMessage{}).Count(&rows)
	if len(q.Messages) != 1 || rows != 1 || app.DroppedMessages.Total()-before != 1 {
		t.Errorf("queued %d, rows %d, dropped %d", len(q.Messages), rows, app.DroppedMessages.Total()-before)
	}
}

// Blank text is dropped only when asked, and never for the frames that are
// kept because of what else they carry.
func TestDropBlankText(t *testing.T) {
	on := core.IntakeConfig{DropBlankText: true, KeepCPDLC: true}
	for _, c := range []struct {
		config     core.IntakeConfig
		kind, text string
		want       bool
	}{
		{core.IntakeConfig{}, core.KindACARS, "", true},
		{on, core.KindACARS, "", false},
		{on, core.KindACARS, " \n", false},
		{on, core.KindACARS, "made up", true},
		{on, core.KindCPDLC, "", true},
	} {
		if got := c.config.DropReason(c.kind, "", "H1", c.text, false) == ""; got != c.want {
			t.Errorf("%t %s %q: kept %t", c.config.DropBlankText, c.kind, c.text, got)
		}
	}
}
