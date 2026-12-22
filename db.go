package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/ncruces/go-sqlite3/gormlite"
	log "github.com/sirupsen/logrus"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

var (
	sqlitePath = "./messages.db"
)

// InitDatabase opens the configured database. A disabled database is SQLite in
// memory, whatever its type says.
func InitDatabase() error {
	c := config.ACARSProcessorSettings.Database
	if !c.Enabled {
		return InitSQLite()
	}
	switch c.Type {
	case "", "sqlite":
		return InitSQLite()
	case "mariadb", "mysql":
		return InitMariaDB()
	}
	return fmt.Errorf("unknown database type %q, use sqlite or mariadb", c.Type)
}

// InitSQLite opens the SQLite database, creating it and its folder if needed.
func InitSQLite() (err error) {
	if !config.ACARSProcessorSettings.Database.Enabled {
		log.Info(Content("Database is not enabled"))
		sqlitePath = ":memory:"
	} else {
		if config.ACARSProcessorSettings.Database.SQLiteDatabasePath != "" {
			sqlitePath = config.ACARSProcessorSettings.Database.SQLiteDatabasePath
		}
		log.Info(Success("Database path set to %s", sqlitePath))
	}
	if sqlitePath != ":memory:" && !strings.HasPrefix(sqlitePath, "file:") {
		if err := createPrivateFile(sqlitePath); err != nil {
			return err
		}
	}
	db, err = gorm.Open(gormlite.Open(sqliteDSN(sqlitePath)), &gorm.Config{})
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	// SQLite has one writer, and an in-memory database exists only inside its
	// connection.
	sqlDB.SetMaxOpenConns(1)
	return nil
}

// createPrivateFile creates the folders of path, and the file, readable by its
// owner only, if it does not exist.
func createPrivateFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// sqliteDSN turns a database path into the URI the driver opens. Settings in
// the URI are applied to every new connection.
func sqliteDSN(path string) string {
	if path == ":memory:" {
		return path
	}
	// busy_timeout goes first so the other pragmas wait for a locked file.
	// _timefmt is the format v2.0.3 stored times in.
	query := url.Values{
		"_pragma":  {"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)"},
		"_timefmt": {"2006-01-02 15:04:05.999999999-07:00"},
	}.Encode()
	if strings.HasPrefix(path, "file:") {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		return path + separator + query
	}
	escaped := (&url.URL{Path: path}).EscapedPath()
	// A leading "//" (a UNC path) would be read as a URI host name.
	if strings.HasPrefix(escaped, "//") {
		escaped = "%2F%2F" + escaped[2:]
	}
	return "file:" + escaped + "?" + query
}

// mariaDBDSN checks the connection string and asks for times as time.Time.
func mariaDBDSN(dsn string) (string, error) {
	if dsn == "" {
		return "", errors.New("mariadb specified but connection string is not set")
	}
	c, err := gomysql.ParseDSN(dsn)
	if err != nil {
		// The error may quote the connection string, which holds the password.
		return "", errors.New("unable to parse the mariadb connection string, expected user:password@tcp(host:port)/database")
	}
	c.ParseTime = true
	return c.FormatDSN(), nil
}

func InitMariaDB() (err error) {
	dsn, err := mariaDBDSN(config.ACARSProcessorSettings.Database.ConnectionString)
	if err != nil {
		return err
	}
	db, err = gorm.Open(mysql.Open(dsn), &gorm.Config{})
	return err
}

func LoadSavedMessages(ctx context.Context, interactive bool) error {
	if err := InitDatabase(); err != nil {
		return fmt.Errorf("unable to open the database: %w", err)
	}
	enabled := config.ACARSProcessorSettings.Database.Enabled
	if err := db.AutoMigrate(ACARSMessage{}, VDLM2Message{}); err != nil {
		return fmt.Errorf("unable to migrate the database: %w", err)
	}

	APMessageQueue := make(chan APMessageQeueueItem, config.ACARSProcessorSettings.MessageQueueSize)

	if enabled {
		am := []ACARSMessage{}
		if err := db.Where("processed = ?", false).Find(&am).Error; err != nil {
			return err
		}
		for _, a := range am {
			if a.Kind == "" {
				a.derive()
			}
			APMessageQueue <- APMessageQeueueItem{
				// Prepare() fills calculated fields
				ACARSMessage: a,
				APMessage:    a.Prepare(),
			}
		}
		log.Info(Content("Loaded %d ACARS messages from the db", len(am)))

		vm := []VDLM2Message{}
		if err := db.Where("processed = ?", false).Find(&vm).Error; err != nil {
			return err
		}
		for _, v := range vm {
			if v.Kind == "" {
				// Rows from v2.0.3 do not say whether there was ACARS data.
				acars := v.VDL2.AVLC.ACARS
				v.HasACARS = acars.Label != "" || acars.MessageText != "" || acars.Registration != ""
				v.derive()
			}
			APMessageQueue <- APMessageQeueueItem{
				VDLM2Message: v,
				APMessage:    v.Prepare(),
			}
		}
		log.Info(Content("Loaded %d VDLM2 messages from the db", len(vm)))
	}

	if interactive {
		go SubscribeToStandardIn(APMessageQueue)
	} else {
		go SubscribeToACARSHub(ctx, APMessageQueue)
	}

	return nil
}
