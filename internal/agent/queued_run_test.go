package agent

import (
	"context"
	"testing"
	"time"

	"charm.land/catwalk/pkg/catwalk"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/db"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/session"
)

func TestTrackedRunWaitsForItsOwnTurn(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	q := db.New(conn)
	sessions, messages := session.NewService(q, conn), message.NewService(q)
	s, err := sessions.Create(ctx, "test")
	require.NoError(t, err)
	_, err = messages.Create(ctx, s.ID, message.CreateMessageParams{
		Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "earlier prompt"}},
	})
	require.NoError(t, err)
	provider := &recordingSummaryModel{}
	a := NewSessionAgent(SessionAgentOptions{
		LargeModel: Model{Model: provider, CatwalkCfg: catwalk.Model{ContextWindow: 32_000}},
		Sessions:   sessions, Messages: messages, Config: config.NewTestStore(nil),
	}).(*sessionAgent)

	_, active := a.reserveRun(ctx, s.ID)
	result := submitTrackedTestRun(ctx, a, s.ID)
	require.Eventually(t, func() bool { return a.QueuedPrompts(s.ID) == 1 }, time.Second, time.Millisecond)
	require.Empty(t, a.takeFollowups(SessionAgentCall{SessionID: s.ID}))
	select {
	case <-result:
		t.Fatal("tracked prompt completed during the preceding turn")
	default:
	}

	a.advanceQueue(ctx, s.ID, active)
	select {
	case got := <-result:
		require.NoError(t, got.err)
		require.Equal(t, "the checkpoint", got.result.Response.Content.Text())
	case <-time.After(time.Second):
		t.Fatal("tracked prompt did not complete")
	}
	history, err := messages.List(ctx, s.ID)
	require.NoError(t, err)
	require.Equal(t, "tracked prompt", history[1].Content().Text)
}

func TestClearQueueCompletesTrackedRunAsCanceled(t *testing.T) {
	ctx := t.Context()
	a := NewSessionAgent(SessionAgentOptions{}).(*sessionAgent)
	_, active := a.reserveRun(ctx, "session")
	defer active.cancel()
	result := submitTrackedTestRun(ctx, a, "session")
	require.Eventually(t, func() bool { return a.QueuedPrompts("session") == 1 }, time.Second, time.Millisecond)
	a.ClearQueue("session")
	select {
	case got := <-result:
		require.ErrorIs(t, got.err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cleared prompt is still waiting")
	}
}

func submitTrackedTestRun(ctx context.Context, a *sessionAgent, sessionID string) <-chan runResult {
	done := make(chan runResult, 1)
	go func() {
		result, err := a.Run(ctx, SessionAgentCall{SessionID: sessionID, Prompt: "tracked prompt", waitForTurn: true})
		done <- runResult{result: result, err: err}
	}()
	return done
}
