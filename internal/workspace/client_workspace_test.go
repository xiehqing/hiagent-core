package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/client"
	"github.com/xiehqing/hiagent-core/internal/proto"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/ui/util"
)

func TestSubscriptionRestoresMissingWorkspaceWithOriginalDatabase(t *testing.T) {
	registration := proto.Workspace{Path: t.TempDir(), DataDir: t.TempDir(), Driver: "mysql", DSN: "test-dsn", RegistrationID: "test-registration"}
	created := make(chan proto.Workspace, 1)
	deleted := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/old/events":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces":
			var body proto.Workspace
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			created <- body
			_ = json.NewEncoder(w).Encode(proto.Workspace{ID: "restored", Path: body.Path, DataDir: body.DataDir})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/restored/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.Method == http.MethodDelete:
			deleted <- r.URL.Path
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	c, err := client.NewClient(registration.Path, "tcp", strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	w := NewClientWorkspace(c, proto.Workspace{ID: "old"}, WithWorkspaceRecovery(registration, nil))
	t.Cleanup(w.subCancel)
	reconnected := make(chan struct{})
	go w.runSubscription(func(msg tea.Msg) {
		if _, ok := msg.(EventsReconnectedMsg); ok {
			close(reconnected)
		}
	})
	select {
	case <-reconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("workspace did not reconnect")
	}
	require.Equal(t, registration, <-created)
	w.Shutdown()
	require.Equal(t, "/v1/workspaces/restored", <-deleted)
}

func TestSubscriptionReconnectsAfterEOF(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			return
		}
		switch attempts.Add(1) {
		case 1:
			w.WriteHeader(http.StatusOK)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keepalive\n\ndata: {\"type\":\"session\",\"payload\":47}\n\n")
			fmt.Fprint(w, "data: {\"type\":\"session\",\"payload\":{\"payload\":{\"id\":\"resumed\"}}}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Error("unexpected additional subscription")
		}
	}))
	t.Cleanup(server.Close)
	c, err := client.NewClient(t.TempDir(), "tcp", strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "workspace"})
	t.Cleanup(ws.Shutdown)

	messages, done := make(chan tea.Msg, 8), make(chan struct{})
	go func() {
		defer close(done)
		ws.runSubscription(func(msg tea.Msg) { messages <- msg })
	}()
	next := func() tea.Msg {
		t.Helper()
		select {
		case msg := <-messages:
			return msg
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for a subscription message")
			return nil
		}
	}
	require.IsType(t, util.InfoMsg{}, next())
	require.IsType(t, EventsReconnectedMsg{}, next())
	event, ok := next().(pubsub.Event[session.Session])
	require.True(t, ok)
	require.Equal(t, "resumed", event.Payload.ID)
	ws.subCancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled event subscription did not exit")
	}
	require.EqualValues(t, 3, attempts.Load())
}
