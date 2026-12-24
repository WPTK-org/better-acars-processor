package testutil

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// MariaDB is an empty database, taken away at the end of the test, on the server
// that BAP_TEST_MARIADB names as root:password@tcp(127.0.0.1:3306)/. CI has one on
// Linux, and there the test fails without it. Elsewhere it is skipped.
func MariaDB(t *testing.T) core.ACARSProcessorDatabaseConfig {
	t.Helper()
	server := os.Getenv("BAP_TEST_MARIADB")
	if server == "" {
		if os.Getenv("GITHUB_ACTIONS") != "" && runtime.GOOS == "linux" {
			t.Fatal("BAP_TEST_MARIADB names no server: see ci.yaml")
		}
		t.Skip("BAP_TEST_MARIADB names no server")
	}
	admin, err := gorm.Open(mysql.Open(server), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("bap_test_%x", rand.Uint64())
	if err := admin.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB, err := admin.DB()
		if err := errors.Join(admin.Exec("DROP DATABASE "+name).Error, err, sqlDB.Close()); err != nil {
			t.Error(err)
		}
	})
	return core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", ConnectionString: server + name}
}

// OpenDatabase opens the database that c describes for the test.
func OpenDatabase(t *testing.T, c core.ACARSProcessorDatabaseConfig) {
	t.Helper()
	OpenDB(t, "") // puts back what is replaced here
	core.Settings.Database = c
	if err := core.InitDatabase(); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := core.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Error(err)
		}
	})
}
