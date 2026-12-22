package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// A saved backlog larger than the queue must not hang startup, and an unset
// queue size means 1000 (B2, R2).
func TestStartupWithBacklog(t *testing.T) {
	for name, size := range map[string]int{"small queue": 1, "unset size": 0} {
		t.Run(name, func(t *testing.T) {
			useConfig(t, Config{})
			openDB(t, filepath.Join(t.TempDir(), "messages.db"))
			if err := migrate(); err != nil {
				t.Fatal(err)
			}
			config.ACARSProcessorSettings.MessageQueueSize = size
			for range 3 {
				if err := db.Create(&ACARSMessage{MessageText: "made up"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&VDLM2Message{}).Error; err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			started := make(chan *messageQueue, 1)
			go func() {
				q, err := startQueue(ctx)
				if err != nil {
					t.Error(err)
				}
				started <- q
			}()
			var q *messageQueue
			select {
			case q = <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("startup hangs")
			}
			// startQueue opened the file again.
			sqlDB, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cancel()
				q.running.Wait()
				close(q.messages)
				if err := sqlDB.Close(); err != nil {
					t.Error(err)
				}
			})
			if size == 0 && cap(q.messages) != 1000 {
				t.Errorf("queue size = %d, want 1000", cap(q.messages))
			}
			waitProcessed(t, 3, 3)
		})
	}
}

func waitProcessed(t *testing.T, wantACARS, wantVDLM2 int64) {
	t.Helper()
	var a, v int64
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		db.Model(&ACARSMessage{}).Where("processed = ?", true).Count(&a)
		db.Model(&VDLM2Message{}).Where("processed = ?", true).Count(&v)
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
		useConfig(t, Config{})
		newTestDB(t)
		config.ACARSProcessorSettings.Database.Enabled = enabled
		q := newMessageQueue(1)
		before := queueDrops.Load()
		read := make(chan struct{})
		go func() {
			defer close(read)
			_ = readLines("test", strings.NewReader(input), func(l []byte) { ingest("test", "", l, q, q.add) })
		}()
		select {
		case <-read:
		case <-time.After(10 * time.Second):
			t.Fatal("the reader is blocked")
		}
		ctx, cancel := context.WithCancel(context.Background())
		go q.feed(ctx)
		want, dropped := []string{"ONE", "TWO", "THREE"}, uint64(0)
		if !enabled {
			want, dropped = want[:1], 2
		}
		for _, text := range want {
			if got := nextText(t, q.messages); got != text {
				t.Errorf("enabled %t: got %q, want %q", enabled, got, text)
			}
		}
		cancel()
		<-q.fed
		// A dropped message is not kept: nothing would ever prune it.
		var rows int64
		db.Unscoped().Model(&ACARSMessage{}).Count(&rows)
		if want := map[bool]int64{true: 2, false: 1}[enabled]; rows != want {
			t.Errorf("enabled %t: %d ACARS rows, want %d", enabled, rows, want)
		}
		if got := queueDrops.Load() - before; got != dropped {
			t.Errorf("enabled %t: dropped %d, want %d", enabled, got, dropped)
		}
	}
}

// failLoads makes the next n queries of the database fail.
func failLoads(t *testing.T, n int32) *atomic.Int32 {
	t.Helper()
	var failed atomic.Int32
	err := db.Callback().Query().Before("gorm:query").Register("test:fail", func(tx *gorm.DB) {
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
			useConfig(t, Config{})
			newTestDB(t)
			m := ACARSMessage{MessageText: "made up"}
			if err := db.Create(&m).Error; err != nil {
				t.Fatal(err)
			}
			failed := failLoads(t, failures)
			q := newMessageQueue(1)
			// A row that is gone is not tried again.
			q.later(rowRef{id: m.ID}, rowRef{id: m.ID + 100})
			ctx, cancel := context.WithCancel(context.Background())
			go q.feed(ctx)
			if failures == 1 {
				if got := nextText(t, q.messages); got != "made up" {
					t.Errorf("got %q", got)
				}
				if ref, ok := q.next(); ok {
					t.Errorf("still pending: %+v", ref)
				}
			} else {
				for deadline := time.Now().Add(10 * time.Second); failed.Load() == 0 && time.Now().Before(deadline); {
					time.Sleep(10 * time.Millisecond)
				}
			}
			cancel()
			select {
			case <-q.fed:
			case <-time.After(time.Second):
				t.Fatal("the feeder did not stop")
			}
		})
	}
}
