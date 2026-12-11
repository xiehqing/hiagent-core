package agent

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/db"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/session"
)

func TestSessionContextStartsAtSummary(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	main, err := sessions.Create(ctx, "Main")
	require.NoError(t, err)
	other, err := sessions.Create(ctx, "Other")
	require.NoError(t, err)

	msgs := message.NewService(q)
	create := func(sessionID string, role message.MessageRole, body string) message.Message {
		m, err := msgs.Create(ctx, sessionID, message.CreateMessageParams{
			Role: role, Parts: []message.ContentPart{message.TextContent{Text: body}},
		})
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "UPDATE messages SET created_at = 100 WHERE id = ?", m.ID)
		require.NoError(t, err)
		return m
	}
	old := create(main.ID, message.User, "compacted")
	anchor := create(main.ID, message.Assistant, "summary")
	followup := create(main.ID, message.User, "follow-up with the same timestamp")
	unrelated := create(other.ID, message.Assistant, "other session")

	main.SummaryMessageID = unrelated.ID
	a := sessionAgent{messages: msgs}
	history, err := a.getSessionMessages(ctx, main)
	require.NoError(t, err)
	require.Len(t, history, 3)
	require.Equal(t, old.ID, history[0].ID)

	// The compacted rows are not deserialized, even when they share the
	// anchor timestamp and can no longer be decoded by this build.
	_, err = conn.ExecContext(ctx, "UPDATE messages SET parts = 'invalid' WHERE id = ?", old.ID)
	require.NoError(t, err)
	main.SummaryMessageID = anchor.ID
	history, err = a.getSessionMessages(ctx, main)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, anchor.ID, history[0].ID)
	require.Equal(t, message.User, history[0].Role)
	require.Equal(t, followup.ID, history[1].ID)

	persisted, err := msgs.Get(ctx, anchor.ID)
	require.NoError(t, err)
	require.Equal(t, message.Assistant, persisted.Role)
}
