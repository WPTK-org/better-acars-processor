package main

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ncruces/go-sqlite3/gormlite"
	log "github.com/sirupsen/logrus"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

var (
	sqlitePath = "./messages.db"
)

func InitSQLite() (err error) {
	// Create the folder path if it doesn't exist
	_, err = os.Stat(sqlitePath)
	if errors.Is(err, fs.ErrNotExist) {
		dirPath := filepath.Dir(sqlitePath)
		if err := os.MkdirAll(dirPath, 0660); err != nil {
			return err
		}
	}
	if !config.ACARSProcessorSettings.Database.Enabled {
		log.Info(Content("Database is not enabled"))
		sqlitePath = ":memory:"
	} else {
		if config.ACARSProcessorSettings.Database.SQLiteDatabasePath != "" {
			sqlitePath = config.ACARSProcessorSettings.Database.SQLiteDatabasePath
		}
		log.Info(Success("Database path set to %s", sqlitePath))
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

func InitMariaDB() (err error) {
	dsn := config.ACARSProcessorSettings.Database.ConnectionString
	if dsn == "" {
		return errors.New("mariadb specified but connection string is not set")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		log.Fatal(Attention("unable to parse mariadb connection string: %s", err))
	}
	q := u.Query()
	q.Set("parseTime", "True")
	u.RawQuery = q.Encode()
	db, err = gorm.Open(mysql.Open(u.String()), &gorm.Config{})
	return err
}

func LoadSavedMessages(ctx context.Context, interactive bool) error {
	switch config.ACARSProcessorSettings.Database.Type {
	case "mariadb":
		if err := InitMariaDB(); err != nil {
			log.Fatal(Attention("unable to initialize mariadb, err: %s", err))
		}
		// SQLite is used as a DB library even if we're not saving messages.
	default:
		if err := InitSQLite(); err != nil {
			log.Fatal(Attention("unable to initialize sqlite, err: %s", err))
		}
	}
	if config.ACARSProcessorSettings.Database.Enabled && config.ACARSProcessorSettings.Database.Type != "" {
		log.Info(Content("%s database initialized", config.ACARSProcessorSettings.Database.Type))
	}

	APMessageQueue := make(chan APMessageQeueueItem, config.ACARSProcessorSettings.MessageQueueSize)

	// ACARS
	am := []ACARSMessage{}
	if err := db.AutoMigrate(ACARSMessage{}); err != nil {
		log.Fatal(Attention("Unable to automigrate ACARSMessage type: %s", err))
	}

	if config.ACARSProcessorSettings.Database.Enabled {
		db.Where("processed = ?", false).Find(&am)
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
	}

	// VDLM2
	vm := []VDLM2Message{}
	if err := db.AutoMigrate(VDLM2Message{}); err != nil {
		log.Fatal(Attention("Unable to automigrate VDLM2Message type: %s", err))
	}

	if config.ACARSProcessorSettings.Database.Enabled {
		db.Where("processed = ?", false).Find(&vm)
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
