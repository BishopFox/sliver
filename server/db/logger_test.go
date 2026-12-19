package db

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/server/configs"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

func TestGORMTracesKeepBoundValuesPrivate(t *testing.T) {
	t.Setenv("SLIVER_ROOT_DIR", t.TempDir())
	var output bytes.Buffer
	logger := logrus.New()
	logger.SetOutput(&output)
	original := gormLog
	gormLog = logrus.NewEntry(logger)
	t.Cleanup(func() { gormLog = original })

	client := sqliteClient(&configs.DatabaseConfig{Dialect: configs.Sqlite, LogLevel: "silent"})
	sqlDB, err := client.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := client.Exec("CREATE TABLE trace_test (value TEXT NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}

	const secret = "synthetic-private-key-sentinel"
	const insert = "INSERT INTO trace_test (value) VALUES (?)"
	for _, test := range []struct {
		name, level, statement string
		slow, wantErr          bool
	}{
		{name: "success", level: "info", statement: insert},
		{name: "error", level: "warn", statement: "INSERT INTO missing_table (value) VALUES (?)", wantErr: true},
		{name: "slow", level: "warn", statement: insert, slow: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.slow {
				// Cross the production slow-query threshold during this write.
				if err := client.Callback().Raw().Before("gorm:raw").Register("test:slow-write", func(*gorm.DB) {
					time.Sleep(1100 * time.Millisecond)
				}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := client.Callback().Raw().Remove("test:slow-write"); err != nil {
						t.Error(err)
					}
				})
			}
			output.Reset()
			session := client.Session(&gorm.Session{Logger: getGormLogger(&configs.DatabaseConfig{LogLevel: test.level})})
			err := session.Exec(test.statement, secret).Error
			if (err != nil) != test.wantErr {
				t.Fatalf("unexpected write result: %v", err)
			}
			logged := output.String()
			if strings.Contains(logged, secret) {
				t.Fatal("SQL trace contains the bound private value")
			}
			if !strings.Contains(logged, test.statement) {
				t.Fatalf("trace omitted parameterized SQL: %s", logged)
			}
			if test.slow && !strings.Contains(logged, "SLOW SQL") {
				t.Fatal("missing slow-query warning")
			}
		})
	}
}
