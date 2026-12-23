package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// A saved backlog larger than the queue must not hang startup, and an unset
// queue size means 1000 (B2, R2).
func TestStartupWithBacklog(t *testing.T) {
	for name, size := range map[string]int{"small queue": 1, "unset size": 0} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{})
			testutil.OpenDB(t, filepath.Join(t.TempDir(), "messages.db"))
			if err := app.Migrate(); err != nil {
				t.Fatal(err)
			}
			core.Settings.MessageQueueSize = size
			for range 3 {
				if err := core.DB.Create(&core.ACARSMessage{MessageText: "made up"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := core.DB.Create(&core.VDLM2Message{}).Error; err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			started := make(chan *app.MessageQueue, 1)
			go func() {
				q, err := app.StartQueue(ctx, app.QueueOptions{})
				if err != nil {
					t.Error(err)
				}
				started <- q
			}()
			var q *app.MessageQueue
			select {
			case q = <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("startup hangs")
			}
			// startQueue opened the file again.
			sqlDB, err := core.DB.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cancel()
				q.Running.Wait()
				close(q.Messages)
				if err := sqlDB.Close(); err != nil {
					t.Error(err)
				}
			})
			if size == 0 && cap(q.Messages) != 1000 {
				t.Errorf("queue size = %d, want 1000", cap(q.Messages))
			}
			waitProcessed(t, 3, 3)
		})
	}
}

func waitProcessed(t *testing.T, wantACARS, wantVDLM2 int64) {
	t.Helper()
	var a, v int64
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", true).Count(&a)
		core.DB.Model(&core.VDLM2Message{}).Where("processed = ?", true).Count(&v)
		if a == wantACARS && v == wantVDLM2 {
			return
		}
	}
	t.Fatalf("processed %d and %d, want %d and %d", a, v, wantACARS, wantVDLM2)
}

// A full queue never blocks a TCP reader: a saved message is picked up later,
// and without a database it is dropped and counted.
func TestFullQueue(t *testing.T) {
	input := line(madeUpACARS, "ONE") + line(madeUpVDLM2, "TWO") + line(madeUpACARS, "THREE")
	for _, enabled := range []bool{true, false} {
		testutil.UseConfig(t, config.Config{})
		testutil.NewTestDB(t)
		core.Settings.Database.Enabled = enabled
		q := app.NewMessageQueue(1)
		before := app.QueueDrops.Load()
		read := make(chan struct{})
		go func() {
			defer close(read)
			_ = app.ReadLines("test", strings.NewReader(input), func(l []byte) { app.Ingest("test", "", l, q, q.Add) })
		}()
		select {
		case <-read:
		case <-time.After(10 * time.Second):
			t.Fatal("the reader is blocked")
		}
		ctx, cancel := context.WithCancel(context.Background())
		go q.Feed(ctx)
		want, dropped := []string{"ONE", "TWO", "THREE"}, uint64(0)
		if !enabled {
			want, dropped = want[:1], 2
		}
		for _, text := range want {
			if got := nextText(t, q.Messages); got != text {
				t.Errorf("enabled %t: got %q, want %q", enabled, got, text)
			}
		}
		cancel()
		<-q.Fed
		// A dropped message is not kept: nothing would ever prune it.
		var rows int64
		core.DB.Unscoped().Model(&core.ACARSMessage{}).Count(&rows)
		if want := map[bool]int64{true: 2, false: 1}[enabled]; rows != want {
			t.Errorf("enabled %t: %d ACARS rows, want %d", enabled, rows, want)
		}
		if got := app.QueueDrops.Load() - before; got != dropped {
			t.Errorf("enabled %t: dropped %d, want %d", enabled, got, dropped)
		}
	}
}

// failLoads makes the next n queries of the database fail.
func failLoads(t *testing.T, n int32) *atomic.Int32 {
	t.Helper()
	var failed atomic.Int32
	err := core.DB.Callback().Query().Before("gorm:query").Register("test:fail", func(tx *gorm.DB) {
		if failed.Load() < n {
			failed.Add(1)
			_ = tx.AddError(errors.New("made-up database error"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return &failed
}

// A saved message that cannot be loaded is tried again, not forgotten until the
// next start (B2), and the wait ends on shutdown.
func TestFeedRetriesFailedLoad(t *testing.T) {
	for name, failures := range map[string]int32{"one failure": 1, "keeps failing": 1000} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{})
			testutil.NewTestDB(t)
			m := core.ACARSMessage{MessageText: "made up"}
			if err := core.DB.Create(&m).Error; err != nil {
				t.Fatal(err)
			}
			failed := failLoads(t, failures)
			q := app.NewMessageQueue(1)
			// A row that is gone is not tried again.
			q.Later(core.RowRef{ID: m.ID}, core.RowRef{ID: m.ID + 100})
			ctx, cancel := context.WithCancel(context.Background())
			go q.Feed(ctx)
			if failures == 1 {
				if got := nextText(t, q.Messages); got != "made up" {
					t.Errorf("got %q", got)
				}
				if ref, ok := q.Next(); ok {
					t.Errorf("still pending: %+v", ref)
				}
			} else {
				for deadline := time.Now().Add(10 * time.Second); failed.Load() == 0 && time.Now().Before(deadline); {
					time.Sleep(10 * time.Millisecond)
				}
			}
			cancel()
			select {
			case <-q.Fed:
			case <-time.After(time.Second):
				t.Fatal("the feeder did not stop")
			}
		})
	}
}
