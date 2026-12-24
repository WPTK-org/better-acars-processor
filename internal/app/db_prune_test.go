package app_test

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// migratedDB opens and migrates a database file for a config that keeps rows
// for days.
func migratedDB(t *testing.T, days int) string {
	t.Helper()
	testutil.UseConfig(t, config.Config{})
	path := filepath.Join(t.TempDir(), "messages.db")
	testutil.OpenDB(t, path)
	core.Settings.Database.RetentionDays = days
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	return path
}

// addRows stores n ACARS rows of the given age in days.
func addRows(t *testing.T, n, age int, processed bool, text string) {
	t.Helper()
	rows := make([]core.ACARSMessage, n)
	for i := range rows {
		rows[i] = core.ACARSMessage{MessageText: text, Processed: processed}
		rows[i].CreatedAt = time.Now().AddDate(0, 0, -age)
	}
	if err := core.DB.CreateInBatches(rows, 200).Error; err != nil {
		t.Fatal(err)
	}
}

func texts(t *testing.T) (got []string) {
	t.Helper()
	if err := core.DB.Unscoped().Model(&core.ACARSMessage{}).Order("id").Pluck("message_text", &got).Error; err != nil {
		t.Fatal(err)
	}
	return got
}

func similarityStep(lookBehind int) config.ProcessingStep {
	b := filters.BuiltinFilter{}
	b.PreviousMessageSimilarity.Similarity = 0.9
	b.PreviousMessageSimilarity.MaximumLookBehind = lookBehind
	return config.ProcessingStep{Filter: filters.FilterStep{Builtin: b}}
}

func TestPruneDeletesOldProcessedRows(t *testing.T) {
	migratedDB(t, 2)
	addRows(t, 1, 3, true, "old")
	addRows(t, 1, 3, false, "old unprocessed")
	addRows(t, 1, 1, true, "new")
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := texts(t), []string{"old unprocessed", "new"}; !slices.Equal(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
}

// The similarity filter still has the rows it looks back at, however old.
func TestPruneKeepsSimilarityHistory(t *testing.T) {
	migratedDB(t, 1)
	config.Active.Steps = []config.ProcessingStep{similarityStep(2), similarityStep(3)}
	for i := range 5 {
		addRows(t, 1, 10, true, strconv.Itoa(i))
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := texts(t), []string{"2", "3", "4"}; !slices.Equal(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
}

func TestPruneDeletesInBatches(t *testing.T) {
	migratedDB(t, 1)
	addRows(t, 1201, 3, true, strings.Repeat("made up ", 50))
	var batches []int64
	err := core.DB.Callback().Delete().After("gorm:delete").Register("test:count", func(tx *gorm.DB) {
		batches = append(batches, tx.RowsAffected)
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := strconv.Atoi(pragma(t, "page_count"))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []int64{500, 500, 201}; !slices.Equal(batches, want) {
		t.Errorf("batches %v, want %v", batches, want)
	}
	after, err := strconv.Atoi(pragma(t, "page_count"))
	if err != nil {
		t.Fatal(err)
	}
	if after > before/2 || pragma(t, "freelist_count") != "0" {
		t.Errorf("%d pages before, %d after: the space was not given back", before, after)
	}
}

// The space is given back a few pages at a time, so that saves get the database
// in between and a stop ends it. The next run carries on.
func TestPruneGivesSpaceBackInSteps(t *testing.T) {
	migratedDB(t, 1)
	addRows(t, 200, 3, true, strings.Repeat("made up ", 500))
	old := app.VacuumPages
	t.Cleanup(func() { app.VacuumPages = old })
	app.VacuumPages = 10
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	err := core.DB.Callback().Raw().After("gorm:raw").Register("test:stop", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "incremental_vacuum") {
			stop()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(ctx); err != nil {
		t.Fatal(err)
	}
	left, err := strconv.Atoi(pragma(t, "freelist_count"))
	if err != nil {
		t.Fatal(err)
	}
	if left <= app.VacuumPages {
		t.Fatalf("%d free pages left, want the stop to end it after one step", left)
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "freelist_count"); got != "0" {
		t.Errorf("%s free pages left after the next run", got)
	}
}

func TestRetention(t *testing.T) {
	for name, c := range map[string]struct {
		database core.ACARSProcessorDatabaseConfig
		days     int
	}{
		"off":                 {core.ACARSProcessorDatabaseConfig{}, 1},
		"off, set":            {core.ACARSProcessorDatabaseConfig{RetentionDays: 7}, 7},
		"in memory":           {core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: ":memory:"}, 1},
		"on disk":             {core.ACARSProcessorDatabaseConfig{Enabled: true}, 0},
		"on disk, set":        {core.ACARSProcessorDatabaseConfig{Enabled: true, RetentionDays: 30}, 30},
		"mariadb":             {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb"}, 0},
		"mariadb, set":        {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", RetentionDays: 2}, 2},
		"off, mariadb, unset": {core.ACARSProcessorDatabaseConfig{Type: "mariadb"}, 1},
	} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Database: c.database}})
		if got := app.RetentionDays(); got != c.days {
			t.Errorf("%s: %d days, want %d", name, got, c.days)
		}
	}
}

func TestNegativeRetentionIsAConfigError(t *testing.T) {
	err := config.CheckSettings(core.ACARSProcessorSettings{Database: core.ACARSProcessorDatabaseConfig{RetentionDays: -1}})
	if err == nil || !strings.Contains(err.Error(), "Database.RetentionDays") {
		t.Errorf("error = %v", err)
	}
}

// The queries are those that the similarity filter and the pruning ask.
func TestHotQueriesUseIndexes(t *testing.T) {
	migratedDB(t, 1)
	addRows(t, 1, 3, true, "old")
	addRows(t, 1, 0, true, "made up")
	queries := recordQueries(t)
	var similar filters.BuiltinFilter
	similar.PreviousMessageSimilarity.Similarity = 0.9
	if _, _, err := similar.FilterSimilarAPMessage(testutil.TextMessage("SOMETHING ELSE")); err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{"idx_acars_messages_recent": true, "idx_vdlm2_messages_recent": true, "idx_acars_messages_age": true, "idx_vdlm2_messages_age": true}
	for _, sql := range queries() {
		if !strings.Contains(sql, "_messages`") {
			continue
		}
		plan := planOf(t, sql)
		index := regexp.MustCompile(`^SEARCH \w+ USING (?:COVERING )?INDEX (\w+_(?:recent|age)) [^;]+$`).FindStringSubmatch(plan)
		if index == nil {
			t.Errorf("%s\nreads by %s", sql, plan)
			continue
		}
		delete(missing, index[1])
	}
	if len(missing) > 0 {
		t.Errorf("no query used %v", slices.Sorted(maps.Keys(missing)))
	}
}

// noIncrementalVacuum turns auto_vacuum off, as in a database from before it.
func noIncrementalVacuum(t *testing.T) {
	t.Helper()
	for _, statement := range []string{"PRAGMA auto_vacuum = 0", "VACUUM"} {
		if err := core.DB.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// The switch to incremental auto_vacuum changes nothing else, and VACUUM is
// atomic, so on its own it takes no backup.
func TestUpgradeTurnsOnIncrementalVacuum(t *testing.T) {
	path := migratedDB(t, 0)
	addRows(t, 3, 1, true, "made up")
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Fatalf("new database: auto_vacuum %s", got)
	}
	noIncrementalVacuum(t)
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s, want 2", got)
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
}

// Work on a large database that can take minutes is said before it begins, and
// not of a small one.
func TestLongWorkOnTheDatabaseIsAnnounced(t *testing.T) {
	const rewriting = "Rewriting the database"
	migratedDB(t, 0)
	addRows(t, 1, 1, true, "made up")
	for _, large := range []bool{false, true} {
		if large {
			addRows(t, 1, 1, true, strings.Repeat("made up ", 3<<20))
		}
		noIncrementalVacuum(t)
		logs := testutil.CaptureLogs(t)
		if err := app.Migrate(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logs.String(), rewriting) != large {
			t.Errorf("large %t, log: %s", large, logs)
		}
	}
}

// A VACUUM that cannot run does not stop the program. The next start tries
// again.
func TestFailedVacuumIsTriedAgain(t *testing.T) {
	path := migratedDB(t, 0)
	noIncrementalVacuum(t)
	if err := core.DB.Exec("PRAGMA busy_timeout = 1").Error; err != nil {
		t.Fatal(err)
	}
	// Another program writing to the database.
	other, err := sql.Open("sqlite3", core.SqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("DELETE FROM acars_messages"); err != nil {
		t.Fatal(err)
	}
	logs := testutil.CaptureLogs(t)
	if err := app.Migrate(); err != nil {
		t.Fatalf("the program would not start: %v", err)
	}
	if !strings.Contains(logs.String(), "auto_vacuum") || !strings.Contains(logs.String(), "SQLITE_TMPDIR") {
		t.Errorf("no warning, log: %s", logs)
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s after another start, want 2", got)
	}
}

// A run stopped part way through the upgrade finishes it the next time.
func TestInterruptedUpgradeRunsAgain(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	for _, statement := range []string{
		"ALTER TABLE vdlm2_messages RENAME COLUMN address TO dst_address",
		"ALTER TABLE vdlm2_messages ADD COLUMN src_address text",
	} {
		if err := core.DB.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	var m core.VDLM2Message
	if err := core.DB.First(&m, 3).Error; err != nil {
		t.Fatal(err)
	}
	if d, s := m.VDL2.AVLC.Destination, m.VDL2.AVLC.Source; d.Address != "DEF002" || d.Type != "Ground station" || s.Status != "Airborne" {
		t.Errorf("destination %+v, source %+v", d, s)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s", got)
	}
	if len(allRows(t, "vdlm2_messages")) != 3 || len(allRows(t, "acars_messages")) != 5 {
		t.Error("rows were lost")
	}
}

// passThrough hands n made-up messages of both kinds to a new queue as a source
// does, and marks each one that done allows as processed.
func passThrough(n int, done func(i int) bool) {
	q := app.NewMessageQueue(1)
	for i := range n {
		format := madeUpACARS
		if i%2 == 1 {
			format = madeUpVDLM2
		}
		text := "MADE UP " + strconv.Itoa(i) + strings.Repeat(" ABCDEFG", 40)
		app.Ingest("test", "", []byte(strings.TrimSpace(line(format, text))), q, q.Add)
		if item := <-q.Messages; done(i) {
			app.MarkProcessed(item)
		}
	}
}

func always(int) bool { return true }

func rowsKept(t *testing.T) (rows int64) {
	t.Helper()
	for _, model := range app.Models {
		var n int64
		if err := core.DB.Unscoped().Model(model).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		rows += n
	}
	return rows
}

// With the database off, only the similarity filter reads messages back. The
// memory it takes does not grow with the messages received.
func TestADisabledDatabaseKeepsWhatTheFilterLooksBackAt(t *testing.T) {
	for name, tc := range map[string]struct {
		steps       []config.ProcessingStep
		least, most int64
	}{
		"no filter":  {nil, 0, 0},
		"the filter": {[]config.ProcessingStep{similarityStep(20)}, 2 * 20, 2*20 + 256},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{Steps: tc.steps})
			testutil.NewTestDB(t)
			testutil.ResetStats(t)
			passThrough(600, always)
			if n := rowsKept(t); n < tc.least || n > tc.most {
				t.Errorf("%d rows are kept, want %d to %d", n, tc.least, tc.most)
			}
		})
	}
}

// A database in memory makes room for new messages with its oldest ones. Those
// that wait are kept.
func TestADatabaseInMemoryMakesRoom(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, ":memory:")
	testutil.ResetStats(t)
	core.Settings.HTTPServer.Tracks = true
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	// Smaller than the real one, for a short test. The messages take over 330
	// pages, room is made above 210, and between two looks they add about 45.
	if err := core.DB.Exec("PRAGMA max_page_count = 280").Error; err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	passThrough(2000, func(i int) bool { return i >= 10 })
	if n := logs.Count("unable to save"); n > 0 {
		t.Errorf("%d messages were not saved", n)
	}
	if n := logs.Count("nearly full"); n != 1 {
		t.Errorf("said %d times that it is nearly full, want once", n)
	}
	var waiting, last int64
	for _, model := range app.Models {
		var n int64
		if err := core.DB.Model(model).Where("processed = ?", false).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		waiting += n
	}
	if err := core.DB.Model(&core.VDLM2Message{}).Where("message_text LIKE ?", "MADE UP 1999 %").Count(&last).Error; err != nil {
		t.Fatal(err)
	}
	if waiting != 10 || last != 1 {
		t.Errorf("%d waiting messages and %d of the newest are kept, want 10 and 1", waiting, last)
	}
}

// With the database off and no filter that looks back, no message is saved, but
// the positions are, and they filled the memory.
func TestPositionsWithoutMessagesMakeRoom(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, "")
	testutil.ResetStats(t)
	core.Settings.HTTPServer.Tracks = true
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := core.DB.Exec("PRAGMA max_page_count = 280").Error; err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	const each, rounds = 8, 10
	for i := range rounds {
		points := make([]app.TrackPoint, 256*each)
		for j := range points {
			points[j] = app.TrackPoint{Aircraft: "N999ZZ", At: int64(i*len(points) + j)}
		}
		if err := core.DB.CreateInBatches(points, 500).Error; err != nil {
			t.Fatalf("the positions of messages %d and up: %v", 256*i, err)
		}
		passThrough(256, always)
	}
	var newest int64
	if err := core.DB.Model(&app.TrackPoint{}).Select("max(at)").Scan(&newest).Error; err != nil {
		t.Fatal(err)
	}
	if newest != rounds*256*each-1 || rowsKept(t) != 0 || logs.Count("nearly full") == 0 {
		t.Errorf("the newest position is %d, %d messages are kept, said %d times that it is nearly full", newest, rowsKept(t), logs.Count("nearly full"))
	}
}

// SQLite in memory that has no room left says so. Past the driver's own limit it
// ended the program.
func TestAFullDatabaseInMemoryIsAnError(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, "")
	if err := core.DB.Exec("CREATE TABLE made_up (b)").Error; err != nil {
		t.Fatal(err)
	}
	for range 400 {
		if err := core.DB.Exec("INSERT INTO made_up VALUES (zeroblob(1000000))").Error; err != nil {
			if !strings.Contains(err.Error(), "full") {
				t.Errorf("error = %v, want that it is full", err)
			}
			return
		}
	}
	t.Error("400 MB fitted")
}

// recordQueries collects the SQL of what is read from the database, with its
// values, until the test ends.
func recordQueries(t *testing.T) func() (sql []string) {
	t.Helper()
	var queries []string
	record := func(tx *gorm.DB) {
		queries = append(queries, tx.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
	}
	if err := errors.Join(core.DB.Callback().Query().After("gorm:query").Register("test:record", record),
		core.DB.Callback().Row().After("gorm:row").Register("test:record", record)); err != nil {
		t.Fatal(err)
	}
	return func() []string { return slices.Clone(queries) }
}

// planOf is how SQLite reads what sql, from recordQueries, asks for.
func planOf(t *testing.T, sql string) string {
	t.Helper()
	var plan []struct{ Detail string }
	if err := core.DB.Raw("EXPLAIN QUERY PLAN " + strings.ReplaceAll(sql, `"`, "'")).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, step := range plan {
		steps = append(steps, step.Detail)
	}
	return strings.Join(steps, "; ")
}

// The digest reads its days by an index. It read the whole table, and with
// SQLite nothing is saved meanwhile.
func TestTheDigestReadsItsDaysOnly(t *testing.T) {
	migratedDB(t, 0)
	addRows(t, 300, 9, true, "old")
	addRows(t, 2, 1, true, "counted")
	addRows(t, 1, 1, false, "counted, not processed")
	addRows(t, 1, 0, true, "after it")
	queries := recordQueries(t)
	now := time.Now()
	text, err := app.DigestText("daily", now.AddDate(0, 0, -1).Add(-time.Hour), now.AddDate(0, 0, -1).Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Messages: 3 ") {
		t.Errorf("the digest is %q, want 3 messages", text)
	}
	asked := queries()
	if len(asked) != 2 {
		t.Fatalf("asked %q", asked)
	}
	for _, sql := range asked {
		if plan := planOf(t, sql); strings.Contains(plan, ";") || !strings.Contains(plan, "(processed=? AND created_at>? AND created_at<?)") {
			t.Errorf("%s\nreads by %s", sql, plan)
		}
	}
}

// Each start reads the whole of both tables for the old word for a ground
// station, so it asks once.
func TestAStartLooksForOldDirectionsOnce(t *testing.T) {
	migratedDB(t, 0)
	addRows(t, 1, 0, true, "made up")
	queries := recordQueries(t)
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	looks := 0
	for _, sql := range queries() {
		if strings.Contains(sql, "Tower") {
			looks++
			if strings.Contains(strings.ToLower(sql), "count(") || !strings.Contains(sql, "LIMIT 1") {
				t.Errorf("%q does not end at the first row", sql)
			}
		}
	}
	if looks != 2 {
		t.Errorf("looked %d times, want once in each table", looks)
	}
}
