package app_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// While one receiver was away, every message waited for the next start and then went
// to all receivers again, so the others got a whole outage twice.
func TestAfterAnOutageAMessageGoesToWhoDoesNotHaveIt(t *testing.T) {
	const messages = 30
	// A webhook, and what it puts before the text of a message. Until the restart the
	// service refuses what starts with LATE, and with 401 what starts with KEY.
	type hook struct{ path, before, delay string }
	works, away := hook{path: "/works"}, hook{path: "/away", before: "LATE "}
	badKey, delayed := hook{path: "/key", before: "KEY "}, hook{path: "/delayed", delay: "1s"}
	short := hook{path: "/short", delay: "1ms"}
	late := hook{path: "/works", before: "LATE "}
	twice := hook{path: "/twice"}
	for name, c := range map[string]struct {
		before, after []hook
		// What gets every message after the restart, once.
		want []hook
	}{
		"the same steps":                     {[]hook{works, away}, []hook{works, away}, []hook{away}},
		"swapped steps":                      {[]hook{works, away}, []hook{away, works}, []hook{away}},
		"one step more":                      {[]hook{works, away}, []hook{{path: "/new"}, works, away}, []hook{{path: "/new"}, away}},
		"without the first step":             {[]hook{works, away}, []hook{away}, []hook{away}},
		"without the receiver that was away": {[]hook{works, away}, []hook{works}, nil},
		"another text":                       {[]hook{works, away}, []hook{{path: "/works", before: "NEW "}, away}, []hook{{path: "/works", before: "NEW "}, away}},
		"another address":                    {[]hook{works, away}, []hook{{path: "/new"}, away}, []hook{{path: "/new"}, away}},
		// It failed for good, but the message comes round and the key is mended.
		"a key that was refused": {[]hook{badKey, away}, []hook{badKey, away}, []hook{badKey, away}},
		// What waits for its delay is dropped at a stop.
		"with a delay":                       {[]hook{delayed, away}, []hook{delayed, away}, []hook{delayed, away}},
		"with a short delay":                 {[]hook{short, away}, []hook{short, away}, []hook{short, away}},
		"two texts to one webhook":           {[]hook{works, late}, []hook{works, late}, []hook{late}},
		"two texts to one webhook, swapped":  {[]hook{works, late}, []hook{late, works}, []hook{late}},
		"two texts to one webhook, one step": {[]hook{works, late}, []hook{late}, []hook{late}},
		// Two with the same settings cannot be told apart, so both get the messages again.
		"two of the same":                  {[]hook{twice, twice}, []hook{twice, twice}, []hook{twice, twice}},
		"two of the same, one step":        {[]hook{twice, twice}, []hook{twice}, []hook{twice}},
		"two of the same, moved":           {[]hook{twice, away, twice}, []hook{away, twice, twice}, []hook{away, twice, twice}},
		"a second of the same":             {[]hook{works, away}, []hook{works, works, away}, []hook{works, works, away}},
		"a second of the same, at the end": {[]hook{works, away}, []hook{works, away, works}, []hook{works, away, works}},
	} {
		t.Run(name, func(t *testing.T) {
			useProgramGlobals(t)
			testutil.NoRetryWait(t)
			captureLog(t)
			var mu sync.Mutex
			back, got := false, map[string]int{}
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				sent := r.URL.Path + " " + string(body)
				switch {
				case !back && (strings.HasPrefix(string(body), "LATE") || r.URL.Path == "/twice" && got[sent] > 0):
					w.WriteHeader(http.StatusTooManyRequests)
				case !back && strings.HasPrefix(string(body), "KEY"):
					w.WriteHeader(http.StatusUnauthorized)
				default:
					got[sent]++
				}
			}))
			defer service.Close()
			core.Settings.Database = core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: filepath.Join(t.TempDir(), "messages.db")}
			start := func(hooks []hook) (q *app.MessageQueue, stop func()) {
				config.Active.Steps = nil
				for _, h := range hooks {
					config.Active.Steps = append(config.Active.Steps, config.ProcessingStep{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
						URL: service.URL + h.path, Method: http.MethodPost, PublicationDelay: core.PublicationDelay{Delay: h.delay},
						PayloadGoTemplate: h.before + `{{ index . "ACARSProcessor.MessageText" }}`,
					}}})
				}
				ctx, cancel := context.WithCancel(context.Background())
				q, err := app.StartQueue(ctx, app.QueueOptions{})
				if err != nil {
					t.Fatal(err)
				}
				return q, func() {
					cancel()
					if err := q.Shutdown(func() {}, core.ShutdownGrace); err != nil {
						t.Error(err)
					}
				}
			}
			waitForRows := func(what, where string) {
				waitFor(t, what, func() bool {
					var acars, vdlm2 int64
					core.DB.Model(&core.ACARSMessage{}).Where(where).Count(&acars)
					core.DB.Model(&core.VDLM2Message{}).Where(where).Count(&vdlm2)
					return acars+vdlm2 == messages
				})
			}

			q, stop := start(c.before)
			for i := range messages {
				format := []string{madeUpACARS, madeUpVDLM2}[i%2]
				app.Ingest("test", "", []byte(strings.TrimSpace(line(format, fmt.Sprintf("MADE UP %d", i)))), q, q.Add)
			}
			waitForRows("the messages to wait for the next start", "NOT processed AND send_attempts = 1")
			stop()

			mu.Lock()
			back = true
			clear(got)
			mu.Unlock()
			want := map[string]int{}
			for i := range messages * min(len(c.want), 1) {
				for _, h := range c.want {
					want[fmt.Sprintf("%s %sMADE UP %d", h.path, h.before, i)]++
				}
			}
			_, stop = start(c.after)
			waitForRows("the messages to be done", "processed AND send_attempts = 1 AND sent_to = ''")
			waitFor(t, "the delayed messages", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= len(want) })
			stop()
			mu.Lock()
			defer mu.Unlock()
			if !maps.Equal(got, want) {
				t.Errorf("after the restart the service got\n%v, want\n%v", got, want)
			}
		})
	}
}
