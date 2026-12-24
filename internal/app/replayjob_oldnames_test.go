package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A condition on the old name of a field an annotator added says the same live,
// in a replay of the recording and in the preview of a draft. The annotator's
// SelectedFields leave the old name out of all three.
func TestReplayReadsTheOldNamesOfFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"aircraft":[{"hex":"zz0001","r":"N00001","gs":450,"rssi":-20.5}]}`)
	}))
	t.Cleanup(server.Close)
	const sent, filtered = "wouldsend", core.StateFiltered
	for name, c := range map[string]struct{ selected, field, want string }{
		"ground speed":          {"", "Tar1090Annotator.GsFIXME", sent},
		"signal":                {"", "Tar1090Annotator.RSSISignalPowerdBm", sent},
		"the new name":          {"", "Tar1090Annotator.GroundSpeedKnots", sent},
		"old name selected":     {"Tar1090Annotator.GsFIXME", "Tar1090Annotator.GsFIXME", sent},
		"only the new selected": {"Tar1090Annotator.GroundSpeedKnots", "Tar1090Annotator.GsFIXME", filtered},
	} {
		t.Run(name, func(t *testing.T) {
			text := fmt.Sprintf(`# A made-up config.
ACARSProcessorSettings:
  LogLevel: warn

Steps:
  - Annotate:
      Tar1090:
        URL: %s
        SelectedFields: [%s]
  - Filter:
      Builtin:
        Fields:
          - {Field: %s, Op: nonempty}
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
        PayloadGoTemplate: x
`, server.URL, c.selected, c.field)
			r := newReplayEnv(t, text, nil)
			testutil.UseConfig(t, parse(t, text))
			line := replayLine(1, "ABCDEFGH")
			// The live run, which keeps what its annotators added.
			lines := app.NewLines()
			p := app.NewPipeline(parse(t, text).Steps, core.NewStore())
			p.NoSend = true
			p.Records = r.e.host.Records()
			p.WithLines(lines)
			msg, err := app.DecodeLine([]byte(line))
			if err != nil {
				t.Fatal(err)
			}
			item := core.NewItem(msg)
			item.Trace.Seq = lines.Add("test", "", []byte(line))
			p.Process(item)
			if got := r.e.host.Messages().Messages[0].Outcome.State; got != c.want {
				t.Fatalf("live: %q, want %q", got, c.want)
			}

			r.e.host.ConfigureRecording(1)
			r.e.host.AddRingLine(line, lines.Ring()[0].Ann)
			r.e.host.ConfigureRecording(0)
			_, _ = r.replay(`{"range":"all"}`)
			if _, rows := r.rows("?change=all"); len(rows) != 1 || rows[0]["outcome"].(map[string]any)["state"] != c.want {
				t.Errorf("replay: %v, want %q", rows, c.want)
			}
			r.preview(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"}]`)
			if rec := r.e.host.Messages().Messages[0]; rec.Draft == nil || rec.Draft.Outcome.State != c.want || rec.Change != "same" {
				t.Errorf("preview: draft %+v, change %q, want %q", rec.Draft, rec.Change, c.want)
			}
		})
	}
}
