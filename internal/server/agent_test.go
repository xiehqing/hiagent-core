package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/agent"
	"github.com/xiehqing/hiagent-core/internal/backend"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/proto"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
)

type attachmentRecordingCoordinator struct {
	agent.Coordinator
	sessionID   string
	prompt      string
	attachments []message.Attachment
	result      *fantasy.AgentResult
	err         error
}

func (c *attachmentRecordingCoordinator) Run(_ context.Context, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	c.sessionID, c.prompt, c.attachments = sessionID, prompt, attachments
	return c.result, c.err
}

func TestTrackedAgentRequestPublishesTerminalResult(t *testing.T) {
	t.Setenv("HIAGENT_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b := backend.New(ctx, config.NewTestStore(nil), nil)
	ws, _, err := b.CreateWorkspace(proto.Workspace{Path: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() {
		ws.AgentCoordinator = nil
		b.DeleteWorkspace(ws.ID)
	})
	ws.AgentCoordinator = &attachmentRecordingCoordinator{
		result: &fantasy.AgentResult{Response: fantasy.Response{
			Content: fantasy.ResponseContent{fantasy.TextContent{Text: "the tracked answer"}},
		}},
	}
	events := ws.Events(ctx)
	body := bytes.NewBufferString(`{"session_id":"session","prompt":"example","run_id":"r1"}`)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/agent", body)
	req.SetPathValue("id", ws.ID)
	response := httptest.NewRecorder()
	(&controllerV1{backend: b, server: &Server{}}).handlePostWorkspaceAgent(response, req)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "r1", response.Header().Get(proto.RunIDHeader))
	for event := range events {
		payload, ok := event.Payload.(pubsub.Event[proto.RunComplete])
		if !ok {
			continue
		}
		require.Equal(t, proto.RunComplete{RunID: "r1", SessionID: "session", Text: "the tracked answer"}, payload.Payload)
		require.Equal(t, pubsub.PayloadTypeRunComplete, wrapEvent(payload).Type)
		return
	}
	t.Fatal("tracked agent completion did not arrive")
}

func TestAgentRequestForwardsAttachments(t *testing.T) {
	t.Setenv("HIAGENT_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	b := backend.New(t.Context(), config.NewTestStore(nil), nil)
	ws, _, err := b.CreateWorkspace(proto.Workspace{Path: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() {
		ws.AgentCoordinator = nil
		b.DeleteWorkspace(ws.ID)
	})

	controller := &controllerV1{backend: b, server: &Server{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/workspaces/{id}/agent", controller.handlePostWorkspaceAgent)
	textFile := proto.Attachment{
		FilePath: "docs/note.txt", FileName: "note.txt", MimeType: "text/plain", Content: []byte("中文附件"),
	}
	imageFile := proto.Attachment{
		FilePath: "images/diagram.png", FileName: "diagram.png", MimeType: "image/png", Content: []byte{0x89, 0x50, 0x4e, 0x47, 0},
	}

	for _, tc := range []struct {
		name    string
		request proto.AgentMessage
		want    []message.Attachment
	}{
		{
			name: "text and image",
			request: proto.AgentMessage{
				SessionID: "session", Prompt: "Compare these", Attachments: []proto.Attachment{textFile, imageFile},
			},
			want: []message.Attachment{message.Attachment(textFile), message.Attachment(imageFile)},
		},
		{
			name:    "text attachment only",
			request: proto.AgentMessage{SessionID: "session", Attachments: []proto.Attachment{textFile}},
			want:    []message.Attachment{message.Attachment(textFile)},
		},
		{
			name:    "prompt only",
			request: proto.AgentMessage{SessionID: "session", Prompt: "Hello"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recording := &attachmentRecordingCoordinator{}
			ws.AgentCoordinator = recording
			body, err := json.Marshal(tc.request)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/v1/workspaces/"+ws.ID+"/agent", bytes.NewReader(body))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, req)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, tc.request.SessionID, recording.sessionID)
			require.Equal(t, tc.request.Prompt, recording.prompt)
			require.Equal(t, tc.want, recording.attachments)
		})
	}
}
