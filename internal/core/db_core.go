package core

import (
	"errors"

	gomysql "github.com/go-sql-driver/mysql"
)

// KeptDays is retentionDays for the database settings c.
func KeptDays(c ACARSProcessorDatabaseConfig) int {
	if c.RetentionDays > 0 {
		return c.RetentionDays
	}
	inMemory := c.Type != "mariadb" && c.Type != "mysql" && c.SQLiteDatabasePath == ":memory:"
	if !c.Enabled || inMemory {
		return 1
	}
	return 0
}

// MariaDBDSN checks the connection string and asks for times as time.Time.
func MariaDBDSN(dsn string) (string, error) {
	if dsn == "" {
		return "", errors.New("mariadb specified but connection string is not set")
	}
	c := parseDSN(dsn)
	if c == nil {
		return "", errors.New("unable to parse the mariadb connection string, expected user:password@tcp(host:port)/database")
	}
	c.ParseTime = true
	// With it on, the server may answer a query by asking for any file the program
	// can read. The program never loads a file into the database.
	c.AllowAllFiles = false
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
