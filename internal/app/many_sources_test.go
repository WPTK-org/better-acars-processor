package app_test

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Several sources, workers and the pruner use one database at once, with a queue
// that overflows all the time: each message is saved once and handled once. The race
// detector has the rest to say.
func TestManySourcesAtOnce(t *testing.T) {
	manySourcesAtOnce(t, core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: filepath.Join(t.TempDir(), "messages.db")})
}

func TestMariaDBWithManySourcesAtOnce(t *testing.T) {
	manySourcesAtOnce(t, testutil.MariaDB(t))
}

func manySourcesAtOnce(t *testing.T, database core.ACARSProcessorDatabaseConfig) {
	const sources, each = 4, 200
	testutil.ResetStats(t)
	cancelWork := testutil.UseShutdownContext(t)
	f := testutil.NewFakeServer(t)
	similar := filters.BuiltinFilter{}
	similar.PreviousMessageSimilarity.Similarity = 0.999
	similar.PreviousMessageSimilarity.MaximumLookBehind = 20
	c := config.Config{Steps: []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: similar}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"}}},
	}}
	c.ACARSProcessorSettings.MessageQueueSize = 5
	hub := &c.ACARSProcessorSettings.ACARSHub
	hub.MaxConcurrentRequests = 6
	var listeners []net.Listener
	for i := range sources {
		l := listen(t, "127.0.0.1:0")
		listeners = append(listeners, l)
		hub.Additional = append(hub.Additional, core.AdditionalConnectionConfig{
			Tag:                 fmt.Sprintf("S%d", i),
			ACARSJSONConnection: core.ACARSJSONConnection{Host: "127.0.0.1"},
			Port:                l.Addr().(*net.TCPAddr).Port,
		})
	}
	testutil.UseConfig(t, c)
	testutil.OpenDB(t, "") // puts back what the start replaces
	core.Settings.Database = database
	core.Settings.Database.RetentionDays = 1
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	q, err := app.LoadSavedMessages(ctx, false, app.QueueOptions{Records: app.NewRecordStore(time.Now()), Lines: app.NewLines()})
	if err != nil {
		t.Fatal(err)
	}
	var others sync.WaitGroup
	for i, l := range listeners {
		others.Go(func() {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for n := range each {
				_, _ = fmt.Fprintf(conn, `{"timestamp":1760000000,"label":"H1","tail":"N%05d","text":"%d %d %s"}`+"\n",
					n, i, n, strings.Repeat(string(rune('A'+(n+i)%26)), 20))
			}
			<-ctx.Done()
		})
	}
	others.Go(func() {
		for ctx.Err() == nil {
			if err := app.PruneDatabase(ctx); err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}
	})
	handled := func() uint64 { return app.FilteredBy.Total() + app.Finished.Load() }
	for deadline := time.Now().Add(2 * time.Minute); handled() < sources*each && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	for _, l := range listeners {
		_ = l.Close()
	}
	others.Wait()
	if err := q.Shutdown(cancelWork, core.ShutdownGrace); err != nil {
		t.Error(err)
	}
	if n := handled(); n != sources*each {
		t.Errorf("%d messages were handled, want %d", n, sources*each)
	}
	if n, sent := app.Finished.Load(), len(f.All()); n != uint64(sent) {
		t.Errorf("%d messages finished and %d were sent", n, sent)
	}
	if drops, failures := app.QueueDrops.Load(), app.DatabaseFailures.Load(); drops != 0 || failures != 0 {
		t.Errorf("%d dropped, %d failures of the database", drops, failures)
	}
	testutil.OpenDatabase(t, database)
	var rows, waiting int64
	if err := core.DB.Model(&core.ACARSMessage{}).Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", false).Count(&waiting).Error; err != nil {
		t.Fatal(err)
	}
	if rows != sources*each || waiting != 0 {
		t.Errorf("%d rows, %d of them not handled, want %d and 0", rows, waiting, sources*each)
	}
}
