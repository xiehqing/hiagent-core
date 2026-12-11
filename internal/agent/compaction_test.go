package agent

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"charm.land/catwalk/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/db"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/testmysql"
)

type recordingSummaryModel struct {
	fantasy.LanguageModel
	calls []fantasy.Call
}

func (m *recordingSummaryModel) Provider() string { return anthropic.Name }
func (m *recordingSummaryModel) Model() string    { return "summary-test" }

func (m *recordingSummaryModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.calls = append(m.calls, call)
	return func(yield func(fantasy.StreamPart) bool) {
		for _, part := range []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeTextStart, ID: "text"},
			{Type: fantasy.StreamPartTypeTextDelta, ID: "text", Delta: "the checkpoint"},
			{Type: fantasy.StreamPartTypeTextEnd, ID: "text"},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{OutputTokens: 5}},
		} {
			if !yield(part) {
				return
			}
		}
	}, nil
}

func TestCompactionPersistsVerbatimTail(t *testing.T) {
	dataDir := t.TempDir()
	testCompactionPersistsVerbatimTail(t, 0, func(ctx context.Context) (*sql.DB, error) {
		return db.Connect(ctx, dataDir)
	})
}

func TestMySQLCompactionPersistsVerbatimTail(t *testing.T) {
	dsn := testmysql.Database(t)
	testCompactionPersistsVerbatimTail(t, 600, func(ctx context.Context) (*sql.DB, error) {
		return db.ConnectMySQL(ctx, dsn)
	})
}

func testCompactionPersistsVerbatimTail(t *testing.T, olderTurns int, open func(context.Context) (*sql.DB, error)) {
	t.Helper()
	ctx := t.Context()
	openConnection := func() *sql.DB {
		conn, err := open(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		return conn
	}
	conn := openConnection()
	q := db.New(conn)
	sessions, messages := session.NewService(q, conn), message.NewService(q)
	s, err := sessions.Create(ctx, "test")
	require.NoError(t, err)

	opts := &config.Options{Compaction: &config.CompactionOptions{TailTokens: new(int64(90))}}
	store := config.NewTestStore(&config.Config{Options: opts})
	provider := &recordingSummaryModel{}
	a := NewSessionAgent(SessionAgentOptions{
		LargeModel: Model{Model: provider, CatwalkCfg: catwalk.Model{ContextWindow: 32_000}},
		Sessions:   sessions, Messages: messages, Config: store,
	}).(*sessionAgent)
	write := func(role message.MessageRole, parts ...message.ContentPart) message.Message {
		msg, err := messages.Create(ctx, s.ID, message.CreateMessageParams{Role: role, Parts: parts})
		require.NoError(t, err)
		return msg
	}
	var firstArchivedID string
	for i := range olderTurns {
		archived := write(message.User, message.TextContent{Text: fmt.Sprintf("Archived request %d", i)})
		if i == 0 {
			firstArchivedID = archived.ID
		}
		write(message.Assistant, message.TextContent{Text: fmt.Sprintf("Archived reply %d", i)})
	}
	write(message.User, message.TextContent{Text: strings.Repeat("old instructions ", 35)})
	write(message.Assistant, message.TextContent{Text: "an old answer"},
		message.ReasoningContent{Thinking: "signed thought", Signature: "previous-signature"})
	write(message.Assistant, message.ReasoningContent{Thinking: "plain reasoning"})
	recent := write(message.User, message.TextContent{Text: "verbatim recent turn"})
	call := write(message.Assistant, message.ToolCall{ID: "call-1", Name: "example", Input: "{}"})
	result := write(message.Tool, message.ToolResult{ToolCallID: "call-1", Content: "verbatim tool result"})
	reply := write(message.Assistant, message.TextContent{Text: "verbatim recent answer"})
	storedMessages, err := messages.List(ctx, s.ID)
	require.NoError(t, err)
	require.Len(t, storedMessages, 2*olderTurns+7)
	require.Equal(t, []string{recent.ID, call.ID, result.ID, reply.ID}, messageIDs(storedMessages[len(storedMessages)-4:]))

	thinking := &anthropic.ProviderOptions{
		Thinking: &anthropic.ThinkingProviderOption{BudgetTokens: 2048},
		Effort:   new(anthropic.EffortHigh),
	}
	providerOptions := fantasy.ProviderOptions{anthropic.Name: thinking}
	require.NoError(t, a.Summarize(ctx, s.ID, providerOptions))
	require.Len(t, provider.calls, 1)
	var sentText strings.Builder
	for _, msg := range provider.calls[0].Prompt {
		for _, part := range msg.Content {
			switch part := part.(type) {
			case fantasy.TextPart:
				sentText.WriteString(part.Text)
			case fantasy.ReasoningPart:
				sentText.WriteString(part.Text)
			}
		}
	}
	require.Contains(t, sentText.String(), "an old answer")
	require.Contains(t, sentText.String(), "plain reasoning")
	require.NotContains(t, sentText.String(), "signed thought")
	require.NotContains(t, sentText.String(), "verbatim")
	summarizerOptions := provider.calls[0].ProviderOptions[anthropic.Name].(*anthropic.ProviderOptions)
	require.Nil(t, summarizerOptions.Thinking)
	require.Nil(t, summarizerOptions.Effort)
	require.NotNil(t, thinking.Thinking)
	require.NotNil(t, thinking.Effort)

	s, err = sessions.Get(ctx, s.ID)
	require.NoError(t, err)
	require.Positive(t, s.PromptTokens)
	summary, err := messages.Get(ctx, s.SummaryMessageID)
	require.NoError(t, err)
	require.Equal(t, recent.ID, summary.FinishPart().CompactionTailID)
	s, err = sessions.Rename(ctx, s.ID, "renamed after compaction")
	require.NoError(t, err)
	require.Equal(t, summary.ID, s.SummaryMessageID)
	if firstArchivedID != "" {
		// Resuming a compacted history must not deserialize archived rows.
		_, err = conn.ExecContext(ctx, "UPDATE messages SET parts = 'invalid' WHERE id = ?", firstArchivedID)
		require.NoError(t, err)
	}

	// Close the original connection and open a new pool before resuming.
	require.NoError(t, conn.Close())
	conn = openConnection()
	q = db.New(conn)
	sessions, messages = session.NewService(q, conn), message.NewService(q)
	a.sessions, a.messages = sessions, messages
	followup := write(message.User, message.TextContent{Text: strings.Repeat("new follow-up ", 20)})
	history, err := a.getSessionMessages(ctx, s)
	require.NoError(t, err)
	require.Equal(t, []string{summary.ID, recent.ID, call.ID, result.ID, reply.ID, followup.ID}, messageIDs(history))
	require.Equal(t, message.User, history[0].Role)
	require.NoError(t, a.Summarize(ctx, s.ID, providerOptions))
	s, err = sessions.Get(ctx, s.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed after compaction", s.Title)
	history, err = a.getSessionMessages(ctx, s)
	require.NoError(t, err)
	require.Equal(t, []string{s.SummaryMessageID, followup.ID}, messageIDs(history))
}

func messageIDs(messages []message.Message) []string {
	ids := make([]string, len(messages))
	for i, msg := range messages {
		ids[i] = msg.ID
	}
	return ids
}

func TestCompactionCutKeepsCallsWithResults(t *testing.T) {
	messages := []message.Message{
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "First"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "call", Name: "example"}}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "Queued while the tool ran"}}},
		{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call", Content: "Output"}}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "Next turn"}}},
	}
	cut, _ := compactionCut(messages, 100)
	require.Equal(t, 4, cut)
	cut, _ = compactionCut(messages[:4], 100)
	require.Equal(t, 4, cut)
	cut, kept := compactionCut(messages, 0)
	require.Equal(t, len(messages), cut)
	require.Zero(t, kept)
}

func TestAutoSummarizeThreshold(t *testing.T) {
	require.False(t, shouldCompact(1000, 799, &config.Options{}))
	require.True(t, shouldCompact(1000, 800, &config.Options{}))
	require.False(t, shouldCompact(250000, 229999, &config.Options{}))
	require.True(t, shouldCompact(250000, 230000, &config.Options{}))

	opts := &config.Options{AutoSummarizeThreshold: new(90)}
	require.False(t, shouldCompact(1000, 899, opts))
	require.True(t, shouldCompact(1000, 900, opts))
	require.False(t, shouldCompact(0, 1000, opts))
	opts.DisableAutoSummarize = true
	require.False(t, shouldCompact(1000, 1000, opts))
}
