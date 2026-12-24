package app

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// The tables the program keeps messages in.
var Models = []any{&core.ACARSMessage{}, &core.VDLM2Message{}}

// The names of the tables of Models.
var messageTables = []string{"acars_messages", "vdlm2_messages"}

// The indexes for the two queries that run all the time: the newest processed
// rows, and the old rows to prune.
var queryIndexes = []struct{ suffix, columns string }{
	{"recent", "processed, deleted_at, id"},
	{"age", "processed, created_at"},
}

// SQLite's number for auto_vacuum = INCREMENTAL.
const incrementalVacuum = 2

// Migrate creates or updates the tables, backing up an existing SQLite database
// first if that will change its tables or indexes. Every step looks at what is there,
// so a start that was interrupted can run it again.
func Migrate() error {
	old, err := tablesWithOldDirection()
	if err != nil {
		return fmt.Errorf("unable to look for old directions: %w", err)
	}
	if core.Settings.Database.Enabled && core.DB.Name() == "sqlite" {
		if err := backupBeforeChange(len(old) > 0); err != nil {
			return fmt.Errorf("unable to back up the database: %w", err)
		}
	}
	if err := renameOldColumns(); err != nil {
		return fmt.Errorf("unable to rename columns: %w", err)
	}
	if err := convertOldAcknowledge(); err != nil {
		return fmt.Errorf("unable to convert old acknowledgements: %w", err)
	}
	if err := core.DB.AutoMigrate(Models...); err != nil {
		return err
	}
	if err := convertOldDirection(old); err != nil {
		return fmt.Errorf("unable to convert old directions: %w", err)
	}
	// Not one of models: it holds no messages, so it has none of their indexes.
	if err := core.DB.AutoMigrate(&core.LLMUsage{}); err != nil {
		return err
	}
	// Only when asked for, so that other databases stay as they were.
	if core.Settings.HTTPServer.Tracks {
		if err := core.DB.AutoMigrate(&TrackPoint{}); err != nil {
			return err
		}
	}
	if err := createIndexes(); err != nil {
		return fmt.Errorf("unable to create indexes: %w", err)
	}
	if core.DB.Name() == "sqlite" {
		// It only lets pruning give space back, so the program runs without
		// it. A full disk would otherwise stop every start.
		if err := enableIncrementalVacuum(); err != nil {
			log.Warn(core.Attention("unable to turn on auto_vacuum, trying again at the next start: %v. It needs free space of the database's size, beside it and in the temporary folder: set SQLITE_TMPDIR to one that has it", err))
		}
	}
	return nil
}

func tableName(model any) (string, error) {
	statement := &gorm.Statement{DB: core.DB}
	err := statement.Parse(model)
	if err != nil {
		return "", err
	}
	return statement.Schema.Table, nil
}

func createIndexes() error {
	for _, model := range Models {
		table, err := tableName(model)
		if err != nil {
			return err
		}
		for _, index := range queryIndexes {
			name := "idx_" + table + "_" + index.suffix
			if core.DB.Migrator().HasIndex(model, name) {
				continue
			}
			if err := core.DB.Exec("CREATE INDEX " + name + " ON " + table + " (" + index.columns + ")").Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func autoVacuum() (mode int, err error) {
	err = core.DB.Raw("PRAGMA auto_vacuum").Scan(&mode).Error
	return mode, err
}

// enableIncrementalVacuum lets pruning give space back. An existing database
// only takes the setting when it is rewritten by VACUUM, once.
func enableIncrementalVacuum() error {
	mode, err := autoVacuum()
	if err != nil || mode == incrementalVacuum {
		return err
	}
	if err := core.DB.Exec("PRAGMA auto_vacuum = INCREMENTAL").Error; err != nil {
		return err
	}
	var pages int64
	if err := core.DB.Raw("PRAGMA page_count").Scan(&pages).Error; err != nil {
		return err
	}
	if pages > largeDatabase {
		log.Info(core.Content("Rewriting the database once so that pruning can give space back. This can take minutes; do not stop the program"))
	}
	return core.DB.Exec("VACUUM").Error
}

// largeDatabase is the pages, of 4 KB, from which on a rewrite of the database is
// said before it begins: 20 MB.
const largeDatabase = 5000

// Columns of the VDLM2 table that had no prefix. Source and destination shared
// them, and they hold the destination's address and type and the source's
// status.
var renamedColumns = [][2]string{{"address", "dst_address"}, {"type", "dst_type"}, {"status", "src_status"}}

// renameOldColumns renames each old column that is still there, so that a start
// that is interrupted carries on where it stopped.
func renameOldColumns() error {
	const table = "vdlm2_messages"
	if !core.DB.Migrator().HasTable(table) {
		return nil
	}
	columns, err := tableColumns(table)
	if err != nil {
		return err
	}
	for _, c := range renamedColumns {
		if !slices.Contains(columns, c[0]) || slices.Contains(columns, c[1]) {
			continue
		}
		if err := core.DB.Exec("ALTER TABLE " + table + " RENAME COLUMN `" + c[0] + "` TO `" + c[1] + "`").Error; err != nil {
			return err
		}
	}
	return nil
}

// tableColumns lists the columns of a table.
func tableColumns(table string) (names []string, err error) {
	// gorm's SQLite HasColumn searches the table's SQL text.
	if core.DB.Name() == "sqlite" {
		err = core.DB.Raw("SELECT name FROM pragma_table_info(?)", table).Scan(&names).Error
		return names, err
	}
	columns, err := core.DB.Migrator().ColumnTypes(table)
	for _, c := range columns {
		names = append(names, c.Name())
	}
	return names, err
}

// convertOldAcknowledge rewrites the 0 and 1 that v2.0.3 stored for false and
// true. A table without has_acars has that schema; in any later one 0 and 1 are
// the block being acknowledged. It runs before the columns are added, so a
// start that is interrupted converts again instead of never.
func convertOldAcknowledge() error {
	for _, table := range messageTables {
		if !core.DB.Migrator().HasTable(table) {
			continue
		}
		columns, err := tableColumns(table)
		if err != nil {
			return err
		}
		if slices.Contains(columns, "has_acars") {
			continue
		}
		for old, text := range map[string]string{"0": "false", "1": "true"} {
			if err := core.DB.Exec("UPDATE "+table+" SET acknowledge = ? WHERE acknowledge = ?", text, old).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// oldDirection and newDirection are the stored words for a ground station,
// before and after it stopped being called the tower.
const oldDirection, newDirection = "Tower", core.FromGroundStation

// tablesWithOldDirection are the tables that hold a row stored as "Tower". It
// reads a whole table that has none, so a start asks once.
func tablesWithOldDirection() (tables []string, err error) {
	for _, table := range messageTables {
		if !core.DB.Migrator().HasTable(table) {
			continue
		}
		columns, err := tableColumns(table)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(columns, "direction") {
			continue
		}
		var found []string
		if err := core.DB.Table(table).Where("direction = ?", oldDirection).Limit(1).Pluck("direction", &found).Error; err != nil {
			return nil, err
		}
		if len(found) > 0 {
			tables = append(tables, table)
		}
	}
	return tables, nil
}

// convertOldDirection rewrites the direction of rows stored as "Tower" in tables.
// Every table holds the word in the direction column, and no other value is
// touched. It writes only when there is a row to change, so a start finds a locked
// or read-only database no worse than before.
func convertOldDirection(tables []string) error {
	for _, table := range tables {
		if err := core.DB.Exec("UPDATE "+table+" SET direction = ? WHERE direction = ?", newDirection, oldDirection).Error; err != nil {
			return err
		}
	}
	return nil
}

// backupBeforeChange backs up a database that Migrate will change. convert is
// whether convertOldDirection has rows to change.
func backupBeforeChange(convert bool) error {
	var file string
	if err := core.DB.Raw("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&file).Error; err != nil {
		return err
	}
	var tables int64
	if err := core.DB.Raw("SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error; err != nil {
		return err
	}
	// In memory, or a new database.
	if file == "" || tables == 0 {
		return nil
	}
	earlier := earlierBackups(file)
	if needed, err := changeNeeded(); err != nil || !needed && !convert {
		return err
	}
	// The start before may have made its copy and then failed, or been killed. A
	// copy for each such start fills the disk, and the first is the one from
	// before the change.
	if n := len(earlier); n > 0 {
		if same, err := sameMessages(earlier[n-1]); err != nil {
			log.Warn(core.Attention("unable to compare the database with %s, so it is backed up again: %v", earlier[n-1], err))
		} else if same {
			log.Info(core.Content("%s has every message of the database, so it is not backed up again", earlier[n-1]))
			return nil
		}
	}
	backup := fmt.Sprintf("%s.%s.bak", file, time.Now().Format("20060102-150405.000"))
	// A kill must not leave part of a copy under the backup's name. VACUUM INTO
	// accepts an empty file, so make it private first.
	partial := backup + ".partial"
	if err := core.CreatePrivateFile(partial); err != nil {
		return err
	}
	log.Info(core.Content("Backing up the database to %s before changing it. A large one takes minutes; do not stop the program", backup))
	err := core.DB.Exec("VACUUM INTO ?", partial).Error
	if err == nil {
		err = os.Rename(partial, backup)
	}
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	log.Info(core.Success("Backed up the database to %s before changing it", backup))
	return nil
}

// earlierBackups are the backups beside the database file, the oldest first. The
// copies that a stop cut off are deleted: nothing can use them.
func earlierBackups(file string) (backups []string) {
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil {
		log.Warn(core.Attention("unable to look for earlier backups: %v", err))
	}
	own := regexp.MustCompile(`^` + regexp.QuoteMeta(filepath.Base(file)) + `\.\d{8}-\d{6}\.\d{3}\.bak(\.partial)?$`)
	for _, entry := range entries {
		name := own.FindStringSubmatch(entry.Name())
		if name == nil || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(filepath.Dir(file), entry.Name())
		if name[1] == "" {
			backups = append(backups, path)
		} else if err := os.Remove(path); err != nil {
			log.Warn(core.Attention("unable to delete the unfinished backup %s: %v", path, err))
		}
	}
	return backups
}

// sameMessages tells whether nothing was written to the messages of the database
// since backup was made of it. A migration changes no updated_at.
func sameMessages(backup string) (bool, error) {
	if err := core.DB.Exec("ATTACH DATABASE ? AS earlier", core.SqliteDSN(backup)+"&mode=ro").Error; err != nil {
		return false, err
	}
	defer core.DB.Exec("DETACH DATABASE earlier")
	type contents struct {
		Messages, Newest int64
		Updated          string
	}
	for _, table := range messageTables {
		var now, then contents
		for schema, into := range map[string]*contents{"main": &now, "earlier": &then} {
			var tables int64
			if err := core.DB.Raw("SELECT count(*) FROM "+schema+".sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&tables).Error; err != nil {
				return false, err
			}
			if tables == 0 {
				continue
			}
			if err := core.DB.Raw("SELECT count(*) AS messages, coalesce(max(id), 0) AS newest, CAST(coalesce(max(updated_at), '') AS TEXT) AS updated FROM " + schema + "." + table).Scan(into).Error; err != nil {
				return false, err
			}
		}
		if now != then {
			return false, nil
		}
	}
	return true, nil
}

// changeNeeded tells whether migrate will change the tables or indexes of an
// existing database. Turning on auto_vacuum does not count: VACUUM is atomic.
func changeNeeded() (bool, error) {
	for _, model := range Models {
		statement := &gorm.Statement{DB: core.DB}
		if err := statement.Parse(model); err != nil {
			return false, err
		}
		table := statement.Schema.Table
		existing, err := tableColumns(table)
		if err != nil {
			return false, err
		}
		for _, column := range statement.Schema.DBNames {
			if !slices.Contains(existing, column) {
				return true, nil
			}
		}
		for _, index := range queryIndexes {
			if !core.DB.Migrator().HasIndex(model, "idx_"+table+"_"+index.suffix) {
				return true, nil
			}
		}
	}
	return false, nil
}
