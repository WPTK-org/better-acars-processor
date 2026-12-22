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
var models = []any{ACARSMessage{}, VDLM2Message{}}

// migrate creates or updates the tables, backing up an existing SQLite database
// first if that will add anything to it.
func migrate() error {
	if config.ACARSProcessorSettings.Database.Enabled && db.Name() == "sqlite" {
		if err := backupBeforeChange(); err != nil {
			return fmt.Errorf("unable to back up the database: %w", err)
		}
	}
	return db.AutoMigrate(models...)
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
	missing, err := columnsMissing()
	if err != nil || !missing {
		return err
	}
	backup := fmt.Sprintf("%s.%s.bak", file, time.Now().Format("20060102-150405.000"))
	// VACUUM INTO accepts an empty file, so make it private first.
	if err := createPrivateFile(backup); err != nil {
		return err
	}
	if err := db.Exec("VACUUM INTO ?", backup).Error; err != nil {
		_ = os.Remove(backup)
		return err
	}
	log.Info(Success("Backed up the database to %s before changing it", backup))
	return nil
}

// columnsMissing tells whether a table lacks any column the program uses.
func columnsMissing() (bool, error) {
	for _, model := range models {
		statement := &gorm.Statement{DB: db}
		if err := statement.Parse(model); err != nil {
			return false, err
		}
		var existing []string
		if err := db.Raw("SELECT name FROM pragma_table_info(?)", statement.Schema.Table).Scan(&existing).Error; err != nil {
			return false, err
		}
		for _, column := range statement.Schema.DBNames {
			if !slices.Contains(existing, column) {
				return true, nil
			}
		}
	}
	return false, nil
}
