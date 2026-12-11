// Package testmysql creates disposable MySQL databases for integration tests.
package testmysql

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Database returns a DSN for a new schema. The configured server account
// needs CREATE and DROP privileges for the generated hiagent_test_* names.
func Database(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("HIAGENT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set HIAGENT_TEST_MYSQL_DSN to run MySQL integration tests")
	}
	cfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err, "invalid MySQL test connection configuration")
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })

	name := "hiagent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.ExecContext(t.Context(), "CREATE DATABASE "+name+" CHARACTER SET utf8mb4")
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := admin.ExecContext(ctx, "DROP DATABASE "+name)
		require.NoError(t, err)
	})

	cfg.DBName = name
	return cfg.FormatDSN()
}
