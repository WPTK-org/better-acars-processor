package app_test

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm/logger"
)

// changes notes each statement that is not a question.
type changes struct {
	logger.Interface
	made []string
}

func (c *changes) Trace(_ context.Context, _ time.Time, statement func() (string, int64), _ error) {
	sql, _ := statement()
	if word, _, _ := strings.Cut(sql, " "); word != "SELECT" && word != "SHOW" {
		c.made = append(c.made, sql)
	}
}

// A database that v2.0.3 made on MariaDB is upgraded as one of SQLite is: the rows
// stay as they were, those that wait are found, and a second start changes nothing.
func TestMariaDBMigratesV203Database(t *testing.T) {
	testutil.OpenDatabase(t, testutil.MariaDB(t))
	dump, err := os.ReadFile(testutil.Repo("testdata/v2.0.3-mariadb.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for statement := range strings.SplitSeq(strings.TrimSpace(strings.ReplaceAll(string(dump), "\r", "")), ";\n") {
		if err := core.DB.Exec(statement).Error; err != nil {
			t.Fatalf("%v: %s", err, statement)
		}
	}
	before := map[string][]map[string]any{"acars_messages": allRows(t, "acars_messages"), "vdlm2_messages": allRows(t, "vdlm2_messages")}
	core.Settings.HTTPServer.Tracks = true
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	seen := &changes{Interface: logger.Discard}
	core.DB.Logger = seen
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if len(seen.made) > 0 {
		t.Errorf("the second start changes the database: %q", seen.made)
	}
	renamed := map[string]string{"address": "dst_address", "type": "dst_type", "status": "src_status"}
	for table, old := range before {
		after := allRows(t, table)
		if len(old) != 4 || len(after) != 4 {
			t.Fatalf("%s: %d rows, then %d", table, len(old), len(after))
		}
		for i, row := range old {
			for column, value := range row {
				if to, ok := renamed[column]; ok && table == "vdlm2_messages" {
					column = to
				}
				// v2.0.3 wrote false as 0 and true as 1.
				if text, ok := map[any]string{"0": "false", "1": "true"}[value]; ok && column == "acknowledge" {
					value = text
				}
				if !reflect.DeepEqual(after[i][column], value) {
					t.Errorf("%s row %d %s: %#v became %#v", table, i, column, value, after[i][column])
				}
			}
		}
	}
	refs, err := app.Backlog()
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, ref := range refs {
		item, err := app.LoadSaved(ref)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, core.GetAPMessageCommonFieldAsString(item.APMessage, "MessageText"))
		app.MarkProcessed(item)
	}
	if want := []string{"MADE UP 1", "MADE UP 3", "MADE UP V1", "MADE UP V3"}; !reflect.DeepEqual(texts, want) {
		t.Errorf("waiting: %q, want %q", texts, want)
	}
	if left, err := app.Backlog(); err != nil || len(left) != 0 {
		t.Errorf("%d are waiting after the work, %v", len(left), err)
	}
}

// A message is kept as it came.
func TestMariaDBKeepsAMessage(t *testing.T) {
	testutil.OpenDatabase(t, testutil.MariaDB(t))
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"plain": "MADE UP", "beyond the basic plane": "MADE UP \U0001F600 \u0000 \uFFFD", "a megabyte": strings.Repeat("A", 1<<20),
	} {
		m := &core.ACARSMessage{MessageText: text}
		if err := core.DB.Create(m).Error; err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var kept core.ACARSMessage
		if err := core.DB.First(&kept, m.ID).Error; err != nil || kept.MessageText != text {
			t.Errorf("%s: %d bytes became %d, %v", name, len(text), len(kept.MessageText), err)
		}
	}
}
