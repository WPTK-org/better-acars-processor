package main

import (
	"errors"

	gomysql "github.com/go-sql-driver/mysql"
)

// keptDays is retentionDays for the database settings c.
func keptDays(c ACARSProcessorDatabaseConfig) int {
	if c.RetentionDays > 0 {
		return c.RetentionDays
	}
	inMemory := c.Type != "mariadb" && c.Type != "mysql" && c.SQLiteDatabasePath == ":memory:"
	if !c.Enabled || inMemory {
		return 1
	}
	return 0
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
