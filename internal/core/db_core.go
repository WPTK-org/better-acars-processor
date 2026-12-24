package core

import (
	"cmp"
	"errors"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
)

// KeptDays is retentionDays for the database settings c.
func KeptDays(c ACARSProcessorDatabaseConfig) int {
	if c.RetentionDays > 0 {
		return c.RetentionDays
	}
	if InMemory(c) {
		return 1
	}
	return 0
}

// InMemory tells whether the database of the settings c is in memory, as a
// disabled one is, whatever its type says.
func InMemory(c ACARSProcessorDatabaseConfig) bool {
	return !c.Enabled || c.Type != "mariadb" && c.Type != "mysql" && c.SQLiteDatabasePath == ":memory:"
}

// How long a MariaDB server may take where the connection string does not say: to
// accept a connection, and to answer a query. One that accepts and says nothing
// would hold the start, the sources and a stop for minutes. Changing a large table
// takes longer than any other query.
const (
	dialLimit      = 10 * time.Second
	queryLimit     = time.Minute
	migrationLimit = time.Hour
)

// MariaDBDSN checks the connection string and adds what the program needs of the
// driver: times as time.Time, and a limit on how long a query may take.
func MariaDBDSN(dsn string) (string, error) { return mariaDBDSN(dsn, queryLimit) }

func mariaDBDSN(dsn string, limit time.Duration) (string, error) {
	if dsn == "" {
		return "", errors.New("type mariadb or mysql needs ConnectionString: user:password@tcp(host:port)/database")
	}
	c := parseDSN(dsn)
	if c == nil {
		return "", errors.New("ConnectionString cannot be read, it must be user:password@tcp(host:port)/database")
	}
	c.ParseTime = true
	// With it on, the server may answer a query by asking for any file the program
	// can read. The program never loads a file into the database.
	c.AllowAllFiles = false
	c.Timeout = cmp.Or(c.Timeout, dialLimit)
	c.ReadTimeout = cmp.Or(c.ReadTimeout, limit)
	c.WriteTimeout = cmp.Or(c.WriteTimeout, limit)
	return c.FormatDSN(), nil
}

// parseDSN is nil for a string the driver cannot read. Its reason is left out:
// it may quote the string, which holds the password.
func parseDSN(dsn string) (c *gomysql.Config) {
	// It panics for "strict", an option it no longer has.
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	c, err := gomysql.ParseDSN(dsn)
	if err != nil {
		return nil
	}
	return c
}
