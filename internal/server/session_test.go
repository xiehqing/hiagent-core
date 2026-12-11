package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/backend"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/proto"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/testmysql"
)

func TestRenameSessionPreservesServerManagedFields(t *testing.T) {
	testRenameSession(t, proto.Workspace{Path: t.TempDir()})
}

func TestMySQLRenameSessionPreservesServerManagedFields(t *testing.T) {
	testRenameSession(t, proto.Workspace{Path: t.TempDir(), Driver: "mysql", DSN: testmysql.Database(t)})
}

func testRenameSession(t *testing.T, workspace proto.Workspace) {
	t.Helper()
	t.Setenv("HIAGENT_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	ctx := t.Context()
	b := backend.New(ctx, config.NewTestStore(nil), nil)
	ws, _, err := b.CreateWorkspace(workspace)
	require.NoError(t, err)
	t.Cleanup(func() { b.DeleteWorkspace(ws.ID) })
	ctl := &controllerV1{backend: b, server: &Server{}}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/workspaces/{id}/sessions/{sid}", ctl.handlePutWorkspaceSession)

	s, err := ws.Sessions.Create(ctx, "old title")
	require.NoError(t, err)
	summary, err := ws.Messages.Create(ctx, s.ID, message.CreateMessageParams{
		Role: message.Assistant, IsSummaryMessage: true, Parts: []message.ContentPart{message.TextContent{Text: "checkpoint"}},
	})
	require.NoError(t, err)
	s.PromptTokens, s.CompletionTokens = 720, 96
	s, err = ws.Sessions.RecordUsage(ctx, s, 0.25, summary.ID)
	require.NoError(t, err)
	todos := []session.Todo{{Content: "Keep this task", Status: session.TodoStatusInProgress}}
	require.NoError(t, ws.Sessions.SetTodos(ctx, s.ID, todos))

	put := func(input any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPut, "/v1/workspaces/"+ws.ID+"/sessions/"+s.ID, bytes.NewReader(body))
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, req)
		return recorder
	}
	// An older client still sends the entire session snapshot.
	rec := put(proto.Session{ID: s.ID, Title: "renamed", PromptTokens: 10, SummaryMessageID: "old-summary"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var saved proto.Session
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
	require.Equal(t, "renamed", saved.Title)
	require.Equal(t, s.SummaryMessageID, saved.SummaryMessageID)
	require.Equal(t, s.PromptTokens, saved.PromptTokens)
	require.Equal(t, s.CompletionTokens, saved.CompletionTokens)
	require.Equal(t, s.Cost, saved.Cost)
	require.EqualValues(t, 1, saved.MessageCount)

	require.Equal(t, http.StatusBadRequest, put(proto.SessionTitle{ID: "wrong-path", Title: "bad rename"}).Code)
	require.Equal(t, http.StatusOK, put(proto.SessionTitle{Title: "title only"}).Code)
	persisted, err := ws.Sessions.Get(ctx, s.ID)
	require.NoError(t, err)
	require.Equal(t, "title only", persisted.Title)
	require.Equal(t, s.SummaryMessageID, persisted.SummaryMessageID)
	require.Equal(t, todos, persisted.Todos)
}
