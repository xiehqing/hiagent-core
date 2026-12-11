package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/backend"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/proto"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
	"github.com/xiehqing/hiagent-core/internal/session"
)

type pausedEventStream struct {
	*httptest.ResponseRecorder
	ready  chan struct{}
	resume <-chan struct{}
}

func (w pausedEventStream) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case <-w.ready:
	default:
		close(w.ready)
	}
	<-w.resume
}

func TestWorkspaceEventStreamClosesOnOverflow(t *testing.T) {
	t.Setenv("HIAGENT_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	b := backend.New(ctx, config.NewTestStore(nil), nil)
	ws, _, err := b.CreateWorkspace(proto.Workspace{Path: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { b.DeleteWorkspace(ws.ID) })
	ctl := &controllerV1{backend: b, server: &Server{}}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil)
	req.SetPathValue("id", ws.ID)

	ready, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	rec := httptest.NewRecorder()
	go func() {
		defer close(done)
		ctl.handleGetWorkspaceEvents(pausedEventStream{rec, ready, resume}, req)
	}()

	select {
	case <-ready:
	case <-ctx.Done():
		close(resume)
		t.Fatal("event stream did not flush headers before the first event")
	}

	for range 256 {
		ws.SendEvent(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent})
	}
	close(resume)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("event stream did not close on overflow")
	}
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.Empty(t, rec.Body.String())
}
