package db

import (
	"database/sql"
	"io/fs"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/testmysql"
)

const (
	legacyMySQLVersion = 20260512000000
	latestMySQLVersion = 20261207000100
)

func TestMySQLMigrations(t *testing.T) {
	t.Run("fresh database and SQLite in the same process", func(t *testing.T) {
		ctx := t.Context()
		dsn := testmysql.Database(t)
		sqlite, err := Connect(ctx, t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, sqlite.Close()) })

		conn, err := ConnectMySQL(ctx, dsn)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		version, err := mysqlMigrations(t, conn).GetDBVersion(ctx)
		require.NoError(t, err)
		require.EqualValues(t, latestMySQLVersion, version)

		require.NoError(t, InitMigrations(conn))
		secondSQLite, err := Connect(ctx, t.TempDir())
		require.NoError(t, err)
		require.NoError(t, secondSQLite.Close())
	})

	t.Run("upgrade an existing session with same-second messages", func(t *testing.T) {
		ctx := t.Context()
		dsn := testmysql.Database(t)
		legacy, err := sql.Open("mysql", dsn)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, legacy.Close()) })
		_, err = mysqlMigrations(t, legacy).UpTo(ctx, legacyMySQLVersion)
		require.NoError(t, err)

		_, err = legacy.ExecContext(ctx, `INSERT INTO sessions
			(id, title, created_at, updated_at, summary_message_id)
			VALUES ('parent', 'legacy title', 100, 100, 'm-summary')`)
		require.NoError(t, err)
		// IDs sort differently from the legacy update timestamps.
		_, err = legacy.ExecContext(ctx, `INSERT INTO messages
			(id, session_id, role, parts, created_at, updated_at, is_summary_message) VALUES
			('z-before', 'parent', 'user', '[]', 100, 101, 0),
			('m-summary', 'parent', 'assistant', '[]', 100, 102, 1),
			('a-after', 'parent', 'user', '[]', 100, 103, 0)`)
		require.NoError(t, err)
		_, err = legacy.ExecContext(ctx, `INSERT INTO files
			(id, session_id, path, content, created_at, updated_at)
			VALUES ('legacy-file', 'parent', 'legacy.txt', 'file content', 100, 100)`)
		require.NoError(t, err)
		_, err = legacy.ExecContext(ctx, "INSERT INTO read_files (session_id, path, read_at) VALUES ('parent', 'legacy.txt', 100)")
		require.NoError(t, err)

		conn, err := ConnectMySQL(ctx, dsn)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		q := New(conn)

		msgs, err := q.ListMessagesFrom(ctx, "parent", "m-summary")
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		require.Equal(t, "m-summary", msgs[0].ID)
		require.Equal(t, "a-after", msgs[1].ID)
		require.EqualValues(t, 102, msgs[0].UpdatedAt)
		require.EqualValues(t, 103, msgs[1].UpdatedAt)

		parent, err := q.GetSessionByID(ctx, "parent")
		require.NoError(t, err)
		require.Equal(t, "m-summary", parent.SummaryMessageID.String)
		require.EqualValues(t, 3, parent.MessageCount)
		files, err := q.ListFilesBySession(ctx, "parent")
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.Equal(t, "file content", files[0].Content)
		reads, err := q.ListSessionReadFiles(ctx, "parent")
		require.NoError(t, err)
		require.Len(t, reads, 1)

		child := strings.Repeat("m", 36) + "$$" + strings.Repeat("c", 96)
		_, err = q.CreateSession(ctx, CreateSessionParams{
			ID: child, Title: "child", ParentSessionID: sql.NullString{String: "parent", Valid: true},
		})
		require.NoError(t, err)
		_, err = q.CreateMessage(ctx, CreateMessageParams{ID: "child-message", SessionID: child, Role: "user", Parts: "[]"})
		require.NoError(t, err)
		_, err = q.CreateFile(ctx, CreateFileParams{ID: "child-file", SessionID: child, Path: "child.txt"})
		require.NoError(t, err)
		require.NoError(t, q.RecordFileRead(ctx, RecordFileReadParams{SessionID: child, Path: "child.txt"}))

		// Rolling back these migrations keeps the longer session ID width
		// so a previously stored subagent can still be read.
		_, err = mysqlMigrations(t, conn).DownTo(ctx, legacyMySQLVersion)
		require.NoError(t, err)
		childSession, err := q.GetSessionByID(ctx, child)
		require.NoError(t, err)
		require.Equal(t, child, childSession.ID)
		require.NoError(t, InitMigrations(conn))
		msgs, err = q.ListMessagesFrom(ctx, "parent", "m-summary")
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		require.Equal(t, "a-after", msgs[1].ID)

		require.NoError(t, q.DeleteSession(ctx, child))
		for _, table := range []string{"messages", "files", "read_files"} {
			var count int
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE session_id = ?", child).Scan(&count))
			require.Zero(t, count, table)
		}
	})
}

func mysqlMigrations(t *testing.T, conn *sql.DB) *goose.Provider {
	t.Helper()
	source, err := fs.Sub(mysqlFS, "migrations_mysql")
	require.NoError(t, err)
	p, err := goose.NewProvider(goose.DialectMySQL, conn, source, goose.WithLogger(goose.NopLogger()))
	require.NoError(t, err)
	return p
}
