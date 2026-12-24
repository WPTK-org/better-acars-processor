package app_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// failUpdates makes every update of a row fail, as a full disk or a server that is
// away does, until end is called.
func failUpdates(t *testing.T) (end func()) {
	t.Helper()
	const name = "test:no_updates"
	db := core.DB
	if err := db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("made-up full disk"))
	}); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := db.Callback().Update().Remove(name); err != nil {
			t.Fatal(err)
		}
	}
}

// A message that was sent and could not be marked so stayed unprocessed, and was
// sent again at the next start, weeks later or not.
func TestAMarkThatFailedIsWrittenLater(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	core.Settings.Database.Enabled = true
	captureLog(t)
	q := app.NewMessageQueue(3)
	for _, format := range []string{madeUpACARS, madeUpVDLM2, madeUpACARS} {
		app.Ingest("test", "", []byte(strings.TrimSpace(line(format, "MADE UP"))), q, q.Add)
	}
	end := failUpdates(t)
	app.MarkProcessed(<-q.Messages)
	app.MarkProcessed(<-q.Messages)
	if left, err := app.WriteUnwritten(); left != 2 || err == nil {
		t.Errorf("%d marks are left, %v: want both, and the error", left, err)
	}
	end()
	if left, err := app.WriteUnwritten(); left != 0 || err != nil {
		t.Errorf("%d marks are left, %v", left, err)
	}
	// Only the message that was not handled.
	refs, err := app.Backlog()
	if want := []core.RowRef{{ID: 2}}; err != nil || !slices.Equal(refs, want) {
		t.Errorf("waiting for the next start: %v, %v, want %v", refs, err, want)
	}
}

// A stop tries once more before it closes the database.
func TestAStopWritesTheMarksThatFailed(t *testing.T) {
	q, stop, cancelWork, path, f, release := startSending(t)
	logs := captureLog(t)
	end := failUpdates(t)
	close(release)
	<-f.Requests
	waitFor(t, "two marks that fail", func() bool { return logs.Count("unable to update") == 2 })
	end()
	stop()
	if err := q.Shutdown(cancelWork, core.ShutdownGrace); err != nil {
		t.Fatal(err)
	}
	if got := processedRows(t, path); !slices.Equal(got, []bool{true, true}) {
		t.Errorf("processed = %v, want both", got)
	}
}
