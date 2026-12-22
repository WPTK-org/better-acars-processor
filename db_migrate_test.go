package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// copyFixtureDB copies testdata/v2.0.3.db, a database written by the upstream
// v2.0.3 program (CGO SQLite) from made-up messages. It holds 5 ACARS and 3
// VDLM2 rows; 2 ACARS and 1 VDLM2 rows were never processed.
func copyFixtureDB(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v2.0.3.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "messages.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func allRows(t *testing.T, table string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := db.Table(table).Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestSQLiteMigratesV203Database(t *testing.T) {
	openDB(t, copyFixtureDB(t))
	tables := map[string]struct{ rows, unprocessed int64 }{
		"acars_messages": {5, 2},
		"vdlm2_messages": {3, 1},
	}
	before := map[string][]map[string]any{}
	for table := range tables {
		before[table] = allRows(t, table)
	}

	if err := migrate(); err != nil {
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
		if err := db.Table(table).Where("processed = ?", false).Count(&unprocessed).Error; err != nil {
			t.Fatal(err)
		}
		if unprocessed != want.unprocessed {
			t.Errorf("%s: %d unprocessed rows, want %d", table, unprocessed, want.unprocessed)
		}
	}

	var acars []ACARSMessage
	if err := db.Order("id").Find(&acars).Error; err != nil {
		t.Fatal(err)
	}
	var vdlm2 []VDLM2Message
	if err := db.Order("id").Find(&vdlm2).Error; err != nil {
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
	if err := db.Create(&ACARSMessage{MessageText: "made up new row"}).Error; err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := db.Raw("SELECT CAST(updated_at AS TEXT) FROM acars_messages ORDER BY updated_at").Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	for _, s := range stored {
		if len(s) < 20 || s[10] != ' ' || strings.HasSuffix(s, "Z") {
			t.Errorf("time %q is not in the v2.0.3 format", s)
		}
	}

	// Migrating again, as every start does, changes nothing.
	schema := func() (s []string) {
		db.Raw("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name").Scan(&s)
		return s
	}
	first := schema()
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	if second := schema(); !reflect.DeepEqual(first, second) {
		t.Errorf("schema changed on the second migration:\n%q\n%q", first, second)
	}
	var check string
	if db.Raw("PRAGMA integrity_check").Scan(&check); check != "ok" {
		t.Errorf("integrity_check = %q", check)
	}
}

// The upgrade keeps the indexes, including the one on the rebuilt table.
func TestSQLiteUpgradeKeepsIndexesAndTypes(t *testing.T) {
	openDB(t, copyFixtureDB(t))
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		for _, index := range []string{"Processed", "DeletedAt"} {
			if !db.Migrator().HasIndex(model, index) {
				t.Errorf("%T has no index on %s", model, index)
			}
		}
	}
	var schema []string
	db.Raw("SELECT sql FROM sqlite_master WHERE type = 'table' ORDER BY name").Scan(&schema)
	t.Log(schema)
}

// v2.0.3 stored false and true as 0 and 1. The upgrade converts them once;
// after that 0 and 1 are the block being acknowledged (B38).
func TestUpgradeConvertsAcknowledgeNumbersOnce(t *testing.T) {
	openDB(t, copyFixtureDB(t))
	tables := []string{"acars_messages", "vdlm2_messages"}
	for _, table := range tables {
		for id, ack := range map[int]any{1: "0", 2: "1", 3: nil} {
			if err := db.Exec("UPDATE "+table+" SET acknowledge = ? WHERE id = ?", ack, id).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(table string, id uint) Ack {
		t.Helper()
		if table == "acars_messages" {
			var m ACARSMessage
			if err := db.First(&m, id).Error; err != nil {
				t.Fatal(err)
			}
			return m.Acknowledge
		}
		var m VDLM2Message
		if err := db.First(&m, id).Error; err != nil {
			t.Fatal(err)
		}
		return m.VDL2.AVLC.ACARS.Acknowledge
	}

	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		for id, want := range map[uint]Ack{1: "false", 2: "true", 3: ""} {
			if got := read(table, id); got != want {
				t.Errorf("%s row %d: ack %q, want %q", table, id, got, want)
			}
		}
	}

	added := map[string][]uint{}
	for _, ack := range []Ack{"0", "1"} {
		a, v := ACARSMessage{Acknowledge: ack}, VDLM2Message{}
		v.VDL2.AVLC.ACARS.Acknowledge = ack
		if err := db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&v).Error; err != nil {
			t.Fatal(err)
		}
		added["acars_messages"] = append(added["acars_messages"], a.ID)
		added["vdlm2_messages"] = append(added["vdlm2_messages"], v.ID)
	}
	// The next start migrates again.
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	for table, ids := range added {
		for i, want := range []Ack{"0", "1"} {
			if got := read(table, ids[i]); got != want {
				t.Errorf("%s new row: ack %q, want %q", table, got, want)
			}
		}
	}
}

// Messages v2.0.3 never processed are replayed with the fields it did not
// store worked out, and are then marked processed.
func TestReplayV203Backlog(t *testing.T) {
	useConfig(t, Config{})
	openDB(t, copyFixtureDB(t))
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	refs, err := backlog()
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 {
		t.Fatalf("backlog of %d, want 3", len(refs))
	}
	for _, ref := range refs {
		item, err := loadSaved(ref)
		if err != nil {
			t.Fatal(err)
		}
		var hasACARS bool
		if ref.vdlm2 {
			hasACARS = item.Message.(*VDLM2Message).HasACARS
		} else {
			hasACARS = item.Message.(*ACARSMessage).HasACARS
		}
		kind := GetAPMessageCommonFieldAsString(item.APMessage, "Kind")
		from := GetAPMessageCommonFieldAsString(item.APMessage, "From")
		// All three have a digit block ID: they came from aircraft.
		if !hasACARS || kind != kindACARS || from != fromAircraft {
			t.Errorf("%+v: HasACARS %t, Kind %q, From %q", ref, hasACARS, kind, from)
		}
		if ref.vdlm2 {
			// v2.0.3 kept one address of the two: the destination's.
			source := item.APMessage["VDLM2Message.VDL2.AVLC.Source.Address"]
			destination := item.APMessage["VDLM2Message.VDL2.AVLC.Destination.Address"]
			if source != "" || destination != "DEF002" {
				t.Errorf("source %q, destination %q", source, destination)
			}
		}
		markProcessed(item)
	}
	if refs, err = backlog(); err != nil || len(refs) != 0 {
		t.Errorf("still unprocessed: %v, %v", refs, err)
	}
	var address string
	if err := db.Raw("SELECT dst_address FROM vdlm2_messages WHERE id = 3").Scan(&address).Error; err != nil || address != "DEF002" {
		t.Errorf("stored address %q, %v", address, err)
	}
}
