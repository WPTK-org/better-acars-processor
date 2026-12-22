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
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/ncruces/go-sqlite3/gormlite"
	log "github.com/sirupsen/logrus"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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
		configured := sqlitePath
		sqlitePath = besideConfig(configured)
		if workDir, err := os.Getwd(); err == nil {
			if err := strandedDatabase(configured, sqlitePath, workDir, exists); err != nil {
				return err
			}
		}
		log.Info(Success("Database path set to %s", sqlitePath))
	}
	// shortcut: a "file:" URI is left to SQLite to create, so its folder must
	// exist and its mode follows the umask; parse the URI if anyone uses one.
	if sqlitePath != ":memory:" && !strings.HasPrefix(sqlitePath, "file:") {
		if err := createPrivateFile(sqlitePath); err != nil {
			return err
		}
	}
	db, err = openGorm(gormlite.Open(sqliteDSN(sqlitePath)))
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

// openGorm opens a database with gorm's logger off. It writes to standard
// output, in colour, with the values of a query, which can be message text.
// Errors are logged by whoever made the query.
func openGorm(dialector gorm.Dialector) (*gorm.DB, error) {
	return gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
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
	db, err = openGorm(mysql.Open(dsn))
	return err
}

// startQueue opens the database, starts the workers and begins feeding them the
// messages left over from the last run. Nothing is queued before the workers
// run, so a backlog of any size cannot block the start. All of it stops when
// ctx is cancelled; shutdown then waits for it.
func startQueue(ctx context.Context) (*messageQueue, error) {
	if err := InitDatabase(); err != nil {
		return nil, fmt.Errorf("unable to open the database: %w", err)
	}
	if err := migrate(); err != nil {
		return nil, fmt.Errorf("unable to migrate the database: %w", err)
	}
	q := newMessageQueue(config.ACARSProcessorSettings.MessageQueueSize)
	// Read before the sources start, so no new message is in the list.
	if config.ACARSProcessorSettings.Database.Enabled {
		refs, err := backlog()
		if err != nil {
			return nil, fmt.Errorf("unable to read saved messages: %w", err)
		}
		q.later(refs...)
		log.Info(Content("Loaded %d unprocessed messages from the db", len(refs)))
	}
	q.stopping = ctx.Done()
	p := newPipeline(config.Steps, q.state)
	p.noSend = dryRun
	startModules(q.state)
	feed, err := startHTTP(ctx, q)
	if err != nil {
		return nil, err
	}
	p.feed = feed
	p.tracks = config.ACARSProcessorSettings.HTTPServer.Tracks
	startWorkers(ctx, &q.running, q.messages, p.process)
	q.running.Go(func() { pruneLoop(ctx) })
	q.running.Go(func() { digestLoop(ctx, q.state, time.Now, sleepFor) })
	q.running.Go(func() { logStats(ctx, q) })
	q.running.Go(func() { q.feed(ctx) })
	return q, nil
}

// LoadSavedMessages starts processing and then the sources.
func LoadSavedMessages(ctx context.Context, interactive bool) (*messageQueue, error) {
	q, err := startQueue(ctx)
	if err != nil {
		return nil, err
	}
	if interactive {
		SubscribeToStandardIn(q)
	} else {
		SubscribeToACARSHub(ctx, q)
	}
	return q, nil
}

// How long a stop waits for work in flight, and then for it to end once it has
// been cancelled.
const (
	shutdownGrace = 10 * time.Second
	cancelGrace   = 3 * time.Second
)

// shutdown ends the program's work, after the context given to startQueue was
// cancelled. It waits for the sources, the feeder and the workers, cancels
// what is left after grace with cancelWork, and closes the database, unless a
// save does not end.
func (q *messageQueue) shutdown(cancelWork context.CancelFunc, grace time.Duration) error {
	log.Info(Content("stopping"))
	done := make(chan struct{})
	go func() {
		// Saved unprocessed, so that the next start sends them. Before the
		// wait, which may outlast the time a stop is given.
		if held := q.hold.flush(); held > 0 && !config.ACARSProcessorSettings.Database.Enabled {
			log.Warn(Attention("lost %d held messages: without an enabled database they cannot wait for the next start", held))
		}
		q.running.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grace):
		log.Warn(Attention("cancelling what is still running; unfinished messages stay unprocessed"))
		cancelWork()
		select {
		case <-done:
		case <-time.After(cancelGrace):
			log.Error(Attention("some work did not stop"))
		}
	}
	q.state.close()
	// Standard input cannot be interrupted, so it may still hand in a line.
	// Closing the gate waits for a save in progress, which may hang.
	closed := make(chan struct{})
	go func() {
		q.gate.Lock()
		q.closed = true
		q.gate.Unlock()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(cancelGrace):
		return errors.New("a message is still being saved, leaving the database open")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
