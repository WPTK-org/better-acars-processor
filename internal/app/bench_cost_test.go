package app_test

// Benchmarks of what a message and a page cost: the database, the queries that
// look back, a line all the way to a receiver, and the answers of the web server.
// CI does not run them. Run with
// `go test -run '^$' -bench . -benchmem ./internal/app`.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm/clause"
)

func BenchmarkDecodeLine(b *testing.B) {
	for name, line := range map[string][]byte{"acars": benchACARS(0), "vdlm2": benchVDLM2(0)} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchDecode(b, line)
			}
		})
	}
}

// The fields of a decoded message, the decoder's part included.
func BenchmarkNewItem(b *testing.B) {
	testutil.UseConfig(b, config.Config{})
	for name, make := range map[string]func(int) []byte{"acars": benchACARS, "vdlm2": benchVDLM2} {
		b.Run(name, func(b *testing.B) {
			var messages []core.Message
			for i := range benchTexts {
				messages = append(messages, benchDecode(b, make(i)))
			}
			core.NewItem(messages[0])
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				core.NewItem(messages[i%len(messages)])
				i++
			}
		})
	}
}

// The two databases a user has: on disk, and in memory when it is off.
func benchDatabases(b *testing.B, run func(b *testing.B)) {
	for _, name := range []string{"disk", "memory"} {
		b.Run(name, func(b *testing.B) {
			testutil.UseConfig(b, config.Config{})
			path := ""
			if name == "disk" {
				path = filepath.Join(b.TempDir(), "messages.db")
			}
			testutil.OpenDB(b, path)
			if err := app.Migrate(); err != nil {
				b.Fatal(err)
			}
			run(b)
		})
	}
}

// A new message is saved once and written back once when it is done.
func BenchmarkSaveMessage(b *testing.B) {
	benchDatabases(b, func(b *testing.B) {
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			b.StopTimer()
			m := benchDecode(b, benchLine(i))
			i++
			b.StartTimer()
			if err := core.DB.Create(m).Error; err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkMarkProcessed(b *testing.B) {
	benchDatabases(b, func(b *testing.B) {
		m := benchDecode(b, benchVDLM2(0))
		if err := core.DB.Create(m).Error; err != nil {
			b.Fatal(err)
		}
		item, err := app.LoadSaved(m.Row().Ref)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			app.MarkProcessed(item)
		}
	})
}

// fillHistory saves n processed messages of each kind.
func fillHistory(b *testing.B, n int) {
	b.Helper()
	var acars []core.ACARSMessage
	var vdlm2 []core.VDLM2Message
	for i := range n {
		a := *benchDecode(b, benchACARS(i)).(*core.ACARSMessage)
		v := *benchDecode(b, benchVDLM2(i)).(*core.VDLM2Message)
		a.Processed, v.Processed = true, true
		a.MessageText += fmt.Sprintf(" MADE UP %d", i)
		v.VDL2.AVLC.ACARS.MessageText += fmt.Sprintf(" MADE UP %d", i)
		acars, vdlm2 = append(acars, a), append(vdlm2, v)
	}
	db := core.DB.Clauses(clause.OnConflict{DoNothing: true})
	if err := db.CreateInBatches(acars, 200).Error; err != nil {
		b.Fatal(err)
	}
	if err := db.CreateInBatches(vdlm2, 200).Error; err != nil {
		b.Fatal(err)
	}
}

// The look back of PreviousMessageSimilarity, with nothing similar: every row
// it may look at is read and compared.
func BenchmarkSimilarity(b *testing.B) {
	for _, rows := range []int{500, 20000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			benchDatabases(b, func(b *testing.B) {
				fillHistory(b, rows)
				f := filters.BuiltinFilter{}
				f.PreviousMessageSimilarity.Similarity = 0.9
				m := core.APMessage{core.ACARSProcessorPrefix + "MessageText": strings.Repeat("NOTHING LIKE IT ", 6)}
				b.ReportAllocs()
				for b.Loop() {
					if similar, _, err := f.FilterSimilarAPMessage(m); similar || err != nil {
						b.Fatal(similar, err)
					}
				}
			})
		})
	}
}

// The whole way of a message without what sends it: decoded, saved, filtered, and
// marked as processed, on a database file with earlier messages in it. The look
// back of PreviousMessageSimilarity is what costs most where it is on.
func BenchmarkWholeMessage(b *testing.B) {
	for _, similarity := range []bool{false, true} {
		b.Run(fmt.Sprintf("similarity=%t", similarity), func(b *testing.B) {
			f := filters.BuiltinFilter{HasText: new(true)}
			if similarity {
				f.PreviousMessageSimilarity.Similarity = 1
			}
			testutil.UseConfig(b, config.Config{})
			testutil.OpenDB(b, filepath.Join(b.TempDir(), "messages.db"))
			if err := app.Migrate(); err != nil {
				b.Fatal(err)
			}
			fillHistory(b, 5000)
			state := core.NewStore()
			b.Cleanup(state.Close)
			p := app.NewPipeline([]config.ProcessingStep{{Filter: filters.FilterStep{Builtin: f}}}, state)
			p.Records = app.NewRecordStore(time.Now())
			q := app.NewMessageQueue(1)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				line := fmt.Appendf(nil, `{"timestamp":%d,"label":"H1","tail":"N00001","text":"%d OTHER"}`, 1770000000+i, i)
				i++
				app.Ingest("bench", "", line, q, func(item core.APMessageQeueueItem) {
					p.Process(item)
					app.MarkProcessed(item)
				})
			}
		})
	}
}

// The memory of DuplicateWindowSeconds, with a window that holds the messages
// of 1,000 aircraft.
func BenchmarkDuplicateWindow(b *testing.B) {
	d := filters.NewDuplicateMemory()
	for i := range 1000 {
		d.SeenBefore(fmt.Sprintf("N%05d/H1/MADE UP MESSAGE", i), time.Hour)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		d.SeenBefore(fmt.Sprintf("N%05d/H1/MADE UP MESSAGE", i%1000), time.Hour)
		i++
	}
}

// A line from a source to a receiver: kept in the ring, decoded, saved, queued,
// taken by a worker, filtered, annotated, posted to a web server on this machine
// and marked as processed.
func BenchmarkLineToReceiver(b *testing.B) {
	for _, name := range []string{"disk", "memory"} {
		b.Run(name, func(b *testing.B) {
			got := make(chan struct{}, 1)
			hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				got <- struct{}{}
			}))
			defer hook.Close()
			c := config.Config{Steps: benchSteps(hook.URL)}
			path := ""
			if name == "disk" {
				path = filepath.Join(b.TempDir(), "messages.db")
				c.ACARSProcessorSettings.Database = core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: path}
			}
			testutil.UseConfig(b, c)
			settings := core.Settings.Database
			testutil.OpenDB(b, path) // restores the globals StartQueue replaces
			core.Settings.Database = settings
			ctx, stop := context.WithCancel(context.Background())
			lines := app.NewLines()
			q, err := app.StartQueue(ctx, app.QueueOptions{Records: app.NewRecordStore(time.Now()), Lines: lines})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				// Only the texts that are not empty: the filter stops the others.
				if len(benchTexts[i%len(benchTexts)][1]) == 0 {
					i++
				}
				app.Ingest("bench", "", benchVDLM2(i), q, q.Add)
				i++
				<-got
			}
			b.StopTimer()
			stop()
			if err := q.Shutdown(func() {}, 10*time.Second); err != nil {
				b.Error(err)
			}
		})
	}
}

// benchHost is a Host with a session and with full rings of records.
func benchHost(b *testing.B) (host *app.Host, h http.Handler, cookie *http.Cookie) {
	b.Helper()
	dir := b.TempDir()
	old := core.ConfigFilePath
	b.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	text := testutil.Repo("examples/config_all_options.yaml")
	data, err := os.ReadFile(text)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath, data, 0o600); err != nil {
		b.Fatal(err)
	}
	testutil.UseConfig(b, config.Config{Steps: benchSteps("http://127.0.0.1:1")})
	host = app.NewHost(app.HostOptions{ConfigDir: dir})
	b.Cleanup(host.Close)
	host.SetRunning(data)
	host.Auth().SetIterations(1000)
	h = host.Handler()
	code, err := os.ReadFile(filepath.Join(dir, "setup-code.txt"))
	if err != nil {
		b.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(string(code)), "password": "made-up password for tests"})
	r := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) == 0 {
		b.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	fillRecords(b, host.Records(), 200)
	return host, h, w.Result().Cookies()[0]
}

func fillRecords(b *testing.B, records *app.RecordStore, n int) {
	b.Helper()
	state := core.NewStore()
	b.Cleanup(state.Close)
	p := app.NewPipeline(config.Active.Steps, state)
	p.NoSend = true
	p.Records = records
	for i := range n {
		p.Process(core.NewItem(benchDecode(b, benchLine(i))))
	}
}

func BenchmarkHTTP(b *testing.B) {
	_, h, cookie := benchHost(b)
	schema, err := os.ReadFile(testutil.Repo("schema.json"))
	if err != nil {
		b.Fatal(err)
	}
	old := app.SchemaJSON
	b.Cleanup(func() { app.SchemaJSON = old })
	app.SchemaJSON = schema
	for _, path := range []string{"/healthz", "/api/status", "/api/messages", "/api/config", "/api/schema", "/metrics", "/pipeline", "/assets/js/shell.js"} {
		b.Run(strings.ReplaceAll(strings.Trim(path, "/"), "/", "_"), func(b *testing.B) {
			b.ReportAllocs()
			size := 0
			for b.Loop() {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code == http.StatusUnauthorized || w.Code >= 500 {
					b.Fatalf("%d %s", w.Code, w.Body)
				}
				size = w.Body.Len()
			}
			b.ReportMetric(float64(size), "body-bytes")
		})
	}
}

// One finished message is put in the store and handed to every open page. Each
// page reads what it is given and makes its JSON, as the event stream does.
func BenchmarkRecordToPages(b *testing.B) {
	testutil.UseConfig(b, config.Config{Steps: benchSteps("http://127.0.0.1:1")})
	for _, pages := range []int{0, 1, app.MaxEventClients} {
		b.Run(fmt.Sprintf("pages=%d", pages), func(b *testing.B) {
			records := app.NewRecordStore(time.Now())
			fillRecords(b, records, 200)
			ctx, stop := context.WithCancel(b.Context())
			var readers sync.WaitGroup
			for range pages {
				sub, end := records.Subscribe()
				readers.Go(func() {
					defer end()
					for {
						select {
						case <-ctx.Done():
							return
						case rec := <-sub.C():
							_, _ = json.Marshal(rec)
						}
					}
				})
			}
			b.ReportAllocs()
			for b.Loop() {
				t := core.NewTrace()
				t.EndProcess(time.Millisecond, false)
				records.Update(t, 1)
			}
			b.StopTimer()
			stop()
			readers.Wait()
		})
	}
}
