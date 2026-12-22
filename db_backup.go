package main

import (
	"fmt"
	"os"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// The tables the program keeps messages in.
var models = []any{&ACARSMessage{}, &VDLM2Message{}}

// The indexes for the two queries that run all the time: the newest processed
// rows, and the old rows to prune.
var queryIndexes = []struct{ suffix, columns string }{
	{"recent", "processed, deleted_at, id"},
	{"age", "processed, created_at"},
}

// SQLite's number for auto_vacuum = INCREMENTAL.
const incrementalVacuum = 2

// migrate creates or updates the tables, backing up an existing SQLite database
// first if that will change its tables or indexes. Every step looks at what is there,
// so a start that was interrupted can run it again.
func migrate() error {
	if config.ACARSProcessorSettings.Database.Enabled && db.Name() == "sqlite" {
		if err := backupBeforeChange(); err != nil {
			return fmt.Errorf("unable to back up the database: %w", err)
		}
	}
	if err := renameOldColumns(); err != nil {
		return fmt.Errorf("unable to rename columns: %w", err)
	}
	if err := convertOldAcknowledge(); err != nil {
		return fmt.Errorf("unable to convert old acknowledgements: %w", err)
	}
	if err := db.AutoMigrate(models...); err != nil {
		return err
	}
	// Not one of models: it holds no messages, so it has none of their indexes.
	if err := db.AutoMigrate(&LLMUsage{}); err != nil {
		return err
	}
	// Only when asked for, so that other databases stay as they were.
	if config.ACARSProcessorSettings.HTTPServer.Tracks {
		if err := db.AutoMigrate(&TrackPoint{}); err != nil {
			return err
		}
	}
	if err := createIndexes(); err != nil {
		return fmt.Errorf("unable to create indexes: %w", err)
	}
	if db.Name() == "sqlite" {
		// It only lets pruning give space back, so the program runs without
		// it. A full disk would otherwise stop every start.
		if err := enableIncrementalVacuum(); err != nil {
			log.Warn(Attention("unable to turn on auto_vacuum, trying again at the next start: %v", err))
		}
	}
	return nil
}

func tableName(model any) (string, error) {
	statement := &gorm.Statement{DB: db}
	err := statement.Parse(model)
	if err != nil {
		return "", err
	}
	return statement.Schema.Table, nil
}

func createIndexes() error {
	for _, model := range models {
		table, err := tableName(model)
		if err != nil {
			return err
		}
		for _, index := range queryIndexes {
			name := "idx_" + table + "_" + index.suffix
			if db.Migrator().HasIndex(model, name) {
				continue
			}
			if err := db.Exec("CREATE INDEX " + name + " ON " + table + " (" + index.columns + ")").Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func autoVacuum() (mode int, err error) {
	err = db.Raw("PRAGMA auto_vacuum").Scan(&mode).Error
	return mode, err
}

// enableIncrementalVacuum lets pruning give space back. An existing database
// only takes the setting when it is rewritten by VACUUM, once.
func enableIncrementalVacuum() error {
	mode, err := autoVacuum()
	if err != nil || mode == incrementalVacuum {
		return err
	}
	if err := db.Exec("PRAGMA auto_vacuum = INCREMENTAL").Error; err != nil {
		return err
	}
	return db.Exec("VACUUM").Error
}

// Columns of the VDLM2 table that had no prefix. Source and destination shared
// them, and they hold the destination's address and type and the source's
// status.
var renamedColumns = [][2]string{{"address", "dst_address"}, {"type", "dst_type"}, {"status", "src_status"}}

// renameOldColumns renames each old column that is still there, so that a start
// that is interrupted carries on where it stopped.
func renameOldColumns() error {
	const table = "vdlm2_messages"
	if !db.Migrator().HasTable(table) {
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
		if err := db.Exec("ALTER TABLE " + table + " RENAME COLUMN `" + c[0] + "` TO `" + c[1] + "`").Error; err != nil {
			return err
		}
	}
	return nil
}

// tableColumns lists the columns of a table.
func tableColumns(table string) (names []string, err error) {
	// gorm's SQLite HasColumn searches the table's SQL text.
	if db.Name() == "sqlite" {
		err = db.Raw("SELECT name FROM pragma_table_info(?)", table).Scan(&names).Error
		return names, err
	}
	columns, err := db.Migrator().ColumnTypes(table)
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
	for _, table := range []string{"acars_messages", "vdlm2_messages"} {
		if !db.Migrator().HasTable(table) || db.Migrator().HasColumn(table, "has_acars") {
			continue
		}
		for old, text := range map[string]string{"0": "false", "1": "true"} {
			if err := db.Exec("UPDATE "+table+" SET acknowledge = ? WHERE acknowledge = ?", text, old).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func backupBeforeChange() error {
	var file string
	if err := db.Raw("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&file).Error; err != nil {
		return err
	}
	var tables int64
	if err := db.Raw("SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error; err != nil {
		return err
	}
	// In memory, or a new database.
	if file == "" || tables == 0 {
		return nil
	}
	needed, err := changeNeeded()
	if err != nil || !needed {
		return err
	}
	backup := fmt.Sprintf("%s.%s.bak", file, time.Now().Format("20060102-150405.000"))
	// A kill must not leave part of a copy under the backup's name. VACUUM INTO
	// accepts an empty file, so make it private first.
	partial := backup + ".partial"
	if err := createPrivateFile(partial); err != nil {
		return err
	}
	err = db.Exec("VACUUM INTO ?", partial).Error
	if err == nil {
		err = os.Rename(partial, backup)
	}
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	log.Info(Success("Backed up the database to %s before changing it", backup))
	return nil
}

// changeNeeded tells whether migrate will change the tables or indexes of an
// existing database. Turning on auto_vacuum does not count: VACUUM is atomic.
func changeNeeded() (bool, error) {
	for _, model := range models {
		statement := &gorm.Statement{DB: db}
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
			if !db.Migrator().HasIndex(model, "idx_"+table+"_"+index.suffix) {
				return true, nil
			}
		}
	}
	return false, nil
}
