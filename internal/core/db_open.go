package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math/bits"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	log "github.com/sirupsen/logrus"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// InitDatabase opens the configured database. A disabled database is SQLite in
// memory, whatever its type says.
func InitDatabase() error {
	c := Settings.Database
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
	if !Settings.Database.Enabled {
		log.Info(Content("Database is not enabled"))
		SqlitePath = ":memory:"
	} else {
		if Settings.Database.SQLiteDatabasePath != "" {
			SqlitePath = Settings.Database.SQLiteDatabasePath
		}
		configured := SqlitePath
		SqlitePath = BesideConfig(configured)
		if workDir, err := os.Getwd(); err == nil {
			if err := StrandedDatabase(configured, SqlitePath, workDir, Exists); err != nil {
				return err
			}
		}
		log.Info(Success("Database path set to %s", SqlitePath))
	}
	// shortcut: a "file:" URI is left to SQLite to create, so its folder must
	// exist and its mode follows the umask; parse the URI if anyone uses one.
	if SqlitePath != ":memory:" && !strings.HasPrefix(SqlitePath, "file:") {
		if err := CreatePrivateFile(SqlitePath); err != nil {
			return err
		}
	}
	DB, err = openGorm(gormlite.Open(SqliteDSN(SqlitePath)))
	if err != nil {
		return err
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	// SQLite has one writer, and an in-memory database exists only inside its
	// connection.
	sqlDB.SetMaxOpenConns(1)
	if SqlitePath == ":memory:" {
		return DB.Exec(fmt.Sprintf("PRAGMA max_page_count = %d", memoryPages)).Error
	}
	return nil
}

// memoryPages is the most pages of 4 KiB a database in memory may have. The driver
// gives it 32 MB in a 32-bit program and 256 MB in a 64-bit one, whatever the
// machine has, and ends the program when SQLite asks for more. SQLite needs a good
// deal more than its pages, so this is half of it, and at this limit it answers
// that it is full, which is an ordinary error.
const memoryPages = 4096 << (3 * (bits.UintSize / 64))

// Database is one that was opened, for the numbers of its rows. Name is what the
// settings call it, so that the same one is known when it is opened again. One in
// memory has none: its rows end with it.
type Database struct {
	DB   *gorm.DB
	Name string
}

// OpenedDatabase is the database that is open now.
func OpenedDatabase() *Database {
	d := &Database{DB: DB}
	switch c := Settings.Database; {
	case InMemory(c):
	case c.Type == "mariadb" || c.Type == "mysql":
		d.Name = c.ConnectionString
	default:
		d.Name = SqlitePath
	}
	return d
}

// Same tells whether a row has the same number in d and in other.
func (d *Database) Same(other *Database) bool {
	return d == other || d != nil && other != nil && d.Name != "" && d.Name == other.Name
}

// restrictFile is restrictToOwner for a file; a test replaces it.
var restrictFile = func(path string) error { return restrictToOwner(path, false) }

// CreatePrivateFile creates the folders of path, and the file, readable by its
// owner only, if it does not exist. Its callers are the database file when it is opened
// and the partial file of a database backup (db_backup.go). A file system that
// cannot hold permissions at all (permissionsUnsupported: on Windows only the
// errors ERROR_NOT_SUPPORTED and ERROR_INVALID_FUNCTION, as FAT and exFAT give;
// a share that answers access denied is not one) leaves the file as it is, with
// a warning, because the
// database opened there before permissions were set at all. Any other failure to
// restrict the file, such as a refused access-list change on NTFS, removes the
// file again and is returned: a database or backup that may be readable by every
// local user is not left behind. auth.json is written with WriteAtomic, which
// refuses in both cases.
func CreatePrivateFile(path string) error {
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
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := restrictFile(path); err != nil {
		if permissionsUnsupported(err) {
			log.Warn(Attention("this file system cannot hold permissions, so %s keeps the ones it gives: %v", path, err))
			return nil
		}
		_ = os.Remove(path)
		return fmt.Errorf("unable to make %s private to its owner: %w", path, err)
	}
	return nil
}

// SqliteDSN turns a database path into the URI the driver opens. Settings in
// the URI are applied to every new connection.
func SqliteDSN(path string) string {
	if path == ":memory:" {
		return path
	}
	// busy_timeout goes first so the other pragmas wait for a locked file.
	// Without the size limit the write-ahead log keeps the largest size it ever
	// had, until the program stops. _timefmt is the format v2.0.3 stored times in.
	query := url.Values{
		"_pragma":  {"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)", "journal_size_limit(67108864)"},
		"_timefmt": {"2006-01-02 15:04:05.999999999-07:00"},
	}.Encode()
	if strings.HasPrefix(path, "file:") {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		return path + separator + query
	}
	// The write-ahead log, which holds messages too, is as private as the file.
	// SQLite does not read a plus as a space.
	query += "&modeof=" + strings.ReplaceAll(url.QueryEscape(path), "+", "%20")
	escaped := (&url.URL{Path: path}).EscapedPath()
	// A leading "//" (a UNC path) would be read as a URI host name.
	if strings.HasPrefix(escaped, "//") {
		escaped = "%2F%2F" + escaped[2:]
	}
	return "file:" + escaped + "?" + query
}

// openGorm opens a database with gorm's logger off. It writes to standard
// output, in colour, with the values of a query, which can be message text.
// Errors are logged by whoever made the query.
func openGorm(dialector gorm.Dialector) (*gorm.DB, error) {
	return gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
}

func InitMariaDB() (err error) {
	dsn, err := MariaDBDSN(Settings.Database.ConnectionString)
	if err != nil {
		return err
	}
	DB, err = openGorm(mysql.Open(dsn))
	if err != nil {
		return err
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	// The server closes a connection that is idle for its wait_timeout. On Windows
	// the driver only finds out at the next query, which then fails.
	sqlDB.SetConnMaxIdleTime(3 * time.Minute)
	return nil
}

// PingDatabase asks the database server of c to take a connection, until ctx is
// done. A database in a file or in memory has nobody to ask.
func PingDatabase(ctx context.Context, c ACARSProcessorDatabaseConfig) error {
	if !c.Enabled || c.Type != "mariadb" && c.Type != "mysql" {
		return nil
	}
	dsn, err := MariaDBDSN(c.ConnectionString)
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return err
	}
	return errors.Join(db.PingContext(ctx), db.Close())
}

// WithLongQueries runs change, which alters the tables, with a DB that lets a
// MariaDB server take migrationLimit for a query. The usual DB was opened first,
// so a server that says nothing has been found out by then.
func WithLongQueries(change func() error) error {
	if DB.Name() != "mysql" {
		return change()
	}
	dsn, err := mariaDBDSN(Settings.Database.ConnectionString, migrationLimit)
	if err != nil {
		return err
	}
	usual := DB
	if DB, err = openGorm(mysql.Open(dsn)); err != nil {
		DB = usual
		return err
	}
	defer func() {
		if sqlDB, err := DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		DB = usual
	}()
	return change()
}

var (
	SqlitePath = "./messages.db"
)
