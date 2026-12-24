package app_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"

	"gorm.io/gorm"
)

func allRows(t *testing.T, table string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := core.DB.Table(table).Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestSQLiteMigratesV203Database(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	tables := map[string]struct{ rows, unprocessed int64 }{
		"acars_messages": {5, 2},
		"vdlm2_messages": {3, 1},
	}
	before := map[string][]map[string]any{}
	for table := range tables {
		before[table] = allRows(t, table)
	}

	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	renamed := map[string]string{"address": "dst_address", "type": "dst_type", "status": "src_status"}

	for table, want := range tables {
		after := allRows(t, table)
		if int64(len(after)) != want.rows || len(before[table]) != len(after) {
			t.Fatalf("%s: %d rows before, %d after, want %d", table, len(before[table]), len(after), want.rows)
		}
		for i, row := range before[table] {
			// A migration may add columns but must not change old values.
			for column, value := range row {
				if new, ok := renamed[column]; ok && table == "vdlm2_messages" {
					column = new
				}
				// v2.0.3 stored false as 0; see TestUpgradeConvertsAcknowledgeNumbersOnce.
				if column == "acknowledge" {
					continue
				}
				if !reflect.DeepEqual(after[i][column], value) {
					t.Errorf("%s row %d %s: %#v became %#v", table, i, column, value, after[i][column])
				}
			}
		}
		var unprocessed int64
		if err := core.DB.Table(table).Where("processed = ?", false).Count(&unprocessed).Error; err != nil {
			t.Fatal(err)
		}
		if unprocessed != want.unprocessed {
			t.Errorf("%s: %d unprocessed rows, want %d", table, unprocessed, want.unprocessed)
		}
	}

	var acars []core.ACARSMessage
	if err := core.DB.Order("id").Find(&acars).Error; err != nil {
		t.Fatal(err)
	}
	var vdlm2 []core.VDLM2Message
	if err := core.DB.Order("id").Find(&vdlm2).Error; err != nil {
		t.Fatal(err)
	}
	if got := acars[3].MessageText; got != "MADE UP BACKLOG SIX" {
		t.Errorf("ACARS text = %q", got)
	}
	if got := vdlm2[2].VDL2.AVLC.ACARS.MessageText; got != "MADE UP BACKLOG SEVEN" {
		t.Errorf("VDLM2 text = %q", got)
	}
	for _, m := range acars {
		if m.CreatedAt.IsZero() || m.UpdatedAt.IsZero() {
			t.Errorf("row %d: times were not read: %s, %s", m.ID, m.CreatedAt, m.UpdatedAt)
		}
	}

	// New rows use the same time text as the old ones.
	if err := core.DB.Create(&core.ACARSMessage{MessageText: "made up new row"}).Error; err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := core.DB.Raw("SELECT CAST(updated_at AS TEXT) FROM acars_messages ORDER BY updated_at").Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	for _, s := range stored {
		if len(s) < 20 || s[10] != ' ' || strings.HasSuffix(s, "Z") {
			t.Errorf("time %q is not in the v2.0.3 format", s)
		}
	}

	// Migrating again, as every start does, changes nothing.
	schema := func() (s []string) {
		core.DB.Raw("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name").Scan(&s)
		return s
	}
	first := schema()
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if second := schema(); !reflect.DeepEqual(first, second) {
		t.Errorf("schema changed on the second migration:\n%q\n%q", first, second)
	}
	var check string
	if core.DB.Raw("PRAGMA integrity_check").Scan(&check); check != "ok" {
		t.Errorf("integrity_check = %q", check)
	}
}

// The upgrade keeps the indexes, including the one on the rebuilt table, and every
// column has the type it has in a new database.
func TestSQLiteUpgradeKeepsIndexesAndTypes(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for _, model := range app.Models {
		for _, index := range []string{"Processed", "DeletedAt"} {
			if !core.DB.Migrator().HasIndex(model, index) {
				t.Errorf("%T has no index on %s", model, index)
			}
		}
	}
	types := func() map[string]string {
		var columns []struct{ Name, Type string }
		if err := core.DB.Raw("SELECT t.name || '.' || c.name AS name, c.type FROM sqlite_master t, pragma_table_info(t.name) c WHERE t.type = 'table'").Scan(&columns).Error; err != nil {
			t.Fatal(err)
		}
		byName := map[string]string{}
		for _, c := range columns {
			byName[c.Name] = c.Type
		}
		return byName
	}
	upgraded := types()
	testutil.OpenDB(t, filepath.Join(t.TempDir(), "new.db"))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	fresh := types()
	if len(fresh) == 0 {
		t.Fatal("a new database has no columns")
	}
	for column, want := range fresh {
		if got := upgraded[column]; got != want {
			t.Errorf("%s has the type %q, in a new database %q", column, got, want)
		}
	}
}

// v2.0.3 stored false and true as 0 and 1. The upgrade converts them once;
// after that 0 and 1 are the block being acknowledged (B38).
func TestUpgradeConvertsAcknowledgeNumbersOnce(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	tables := []string{"acars_messages", "vdlm2_messages"}
	for _, table := range tables {
		for id, ack := range map[int]any{1: "0", 2: "1", 3: nil} {
			if err := core.DB.Exec("UPDATE "+table+" SET acknowledge = ? WHERE id = ?", ack, id).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(table string, id uint) core.Ack {
		t.Helper()
		if table == "acars_messages" {
			var m core.ACARSMessage
			if err := core.DB.First(&m, id).Error; err != nil {
				t.Fatal(err)
			}
			return m.Acknowledge
		}
		var m core.VDLM2Message
		if err := core.DB.First(&m, id).Error; err != nil {
			t.Fatal(err)
		}
		return m.VDL2.AVLC.ACARS.Acknowledge
	}

	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		for id, want := range map[uint]core.Ack{1: "false", 2: "true", 3: ""} {
			if got := read(table, id); got != want {
				t.Errorf("%s row %d: ack %q, want %q", table, id, got, want)
			}
		}
	}

	added := map[string][]uint{}
	for _, ack := range []core.Ack{"0", "1"} {
		a, v := core.ACARSMessage{Acknowledge: ack}, core.VDLM2Message{}
		v.VDL2.AVLC.ACARS.Acknowledge = ack
		if err := core.DB.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		if err := core.DB.Create(&v).Error; err != nil {
			t.Fatal(err)
		}
		added["acars_messages"] = append(added["acars_messages"], a.ID)
		added["vdlm2_messages"] = append(added["vdlm2_messages"], v.ID)
	}
	// The next start migrates again.
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for table, ids := range added {
		for i, want := range []core.Ack{"0", "1"} {
			if got := read(table, ids[i]); got != want {
				t.Errorf("%s new row: ack %q, want %q", table, got, want)
			}
		}
	}
}

// Rows written when a ground station was called "Tower" read "Ground station"
// after the upgrade, once; aircraft rows and rows written since are not touched.
func TestUpgradeRewritesTowerDirection(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	// The database of a 3.0 build from before the rename.
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	tables := []string{"acars_messages", "vdlm2_messages"}
	for _, table := range tables {
		for id, from := range map[int]string{1: "Tower", 2: "Aircraft", 3: ""} {
			if err := core.DB.Exec("UPDATE "+table+" SET direction = ? WHERE id = ?", from, id).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	read := func(table string, id uint) (from string) {
		t.Helper()
		if err := core.DB.Table(table).Select("direction").Where("id = ?", id).Scan(&from).Error; err != nil {
			t.Fatal(err)
		}
		return from
	}
	for _, table := range tables {
		for id, want := range map[uint]string{1: "Ground station", 2: "Aircraft", 3: ""} {
			if got := read(table, id); got != want {
				t.Errorf("%s row %d: direction %q, want %q", table, id, got, want)
			}
		}
	}
	// The row is read as a message with the new word.
	var m core.ACARSMessage
	if err := core.DB.First(&m, 1).Error; err != nil || m.From != core.FromGroundStation {
		t.Errorf("From = %q, %v, want %q", m.From, err, core.FromGroundStation)
	}
}

// Messages v2.0.3 never processed are replayed with the fields it did not
// store worked out, and are then marked processed.
func TestReplayV203Backlog(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	refs, err := app.Backlog()
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 {
		t.Fatalf("backlog of %d, want 3", len(refs))
	}
	for _, ref := range refs {
		item, err := app.LoadSaved(ref)
		if err != nil {
			t.Fatal(err)
		}
		var hasACARS bool
		if ref.VDLM2 {
			hasACARS = item.Message.(*core.VDLM2Message).HasACARS
		} else {
			hasACARS = item.Message.(*core.ACARSMessage).HasACARS
			// The column has kept the name of the field's first days.
			var level float64
			if err := core.DB.Raw("SELECT signald_bm FROM acars_messages WHERE id = ?", ref.ID).Scan(&level).Error; err != nil || level == 0 {
				t.Fatalf("%+v: stored level %v, %v", ref, level, err)
			}
			for _, field := range []string{"ACARSMessage.SignaldB", "ACARSMessage.SignaldBm", "ACARSProcessor.SignalLeveldB"} {
				if item.APMessage[field] != level {
					t.Errorf("%+v: %s is %v, and the row has %v", ref, field, item.APMessage[field], level)
				}
			}
		}
		kind := core.GetAPMessageCommonFieldAsString(item.APMessage, "Kind")
		from := core.GetAPMessageCommonFieldAsString(item.APMessage, "From")
		// All three have a digit block ID: they came from aircraft.
		if !hasACARS || kind != core.KindACARS || from != core.FromAircraft {
			t.Errorf("%+v: HasACARS %t, Kind %q, From %q", ref, hasACARS, kind, from)
		}
		if ref.VDLM2 {
			// v2.0.3 kept one address of the two: the destination's.
			source := item.APMessage["VDLM2Message.VDL2.AVLC.Source.Address"]
			destination := item.APMessage["VDLM2Message.VDL2.AVLC.Destination.Address"]
			if source != "" || destination != "DEF002" {
				t.Errorf("source %q, destination %q", source, destination)
			}
		}
		if to := *item.Message.Row().SentTo; to != "" {
			t.Errorf("%+v: sent to %q already", ref, to)
		}
		app.MarkProcessed(item)
	}
	if refs, err = app.Backlog(); err != nil || len(refs) != 0 {
		t.Errorf("still unprocessed: %v, %v", refs, err)
	}
	var address string
	if err := core.DB.Raw("SELECT dst_address FROM vdlm2_messages WHERE id = 3").Scan(&address).Error; err != nil || address != "DEF002" {
		t.Errorf("stored address %q, %v", address, err)
	}
}

// A look at the columns that fails is an error, and not an old database, whose
// block numbers 0 and 1 would be read as false and true.
func TestFailedLookAtTheColumnsConvertsNothing(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, filepath.Join(t.TempDir(), "messages.db"))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := core.DB.Create(&core.ACARSMessage{MessageText: "made up", Acknowledge: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	const name = "made up fault"
	if err := core.DB.Callback().Row().Before("gorm:row").Register(name, func(tx *gorm.DB) {
		if asked := tx.Statement.SQL.String(); strings.Contains(fmt.Sprint(tx.Statement.Vars), "has_acars") || strings.Contains(asked, "pragma_table_info") {
			_ = tx.AddError(errors.New(name))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.ConvertOldAcknowledge(); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("error %v", err)
	}
	if err := core.DB.Callback().Row().Remove(name); err != nil {
		t.Fatal(err)
	}
	var m core.ACARSMessage
	if err := core.DB.First(&m).Error; err != nil || m.Acknowledge != "1" {
		t.Errorf("acknowledges %q (%v), not 1", m.Acknowledge, err)
	}
}
