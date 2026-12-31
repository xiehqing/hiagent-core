package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
)

type testMCP struct {
	noPing                       atomic.Bool
	label                        string
	url                          string
	gets, connects, lists, calls atomic.Int32
	before                       func(*http.Request, string) bool
}

func newTestMCP(t *testing.T, label string, before func(*http.Request, string) bool) *testMCP {
	t.Helper()
	s := &testMCP{label: label, before: before}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *testMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.gets.Add(1)
		w.WriteHeader(405)
		return
	case http.MethodDelete:
		w.WriteHeader(200)
		return
	}
	var req struct {
		ID     json.RawMessage
		Method string
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", 400)
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(202)
		return
	}
	if req.Method == "tools/list" {
		s.lists.Add(1)
	}
	if req.Method == "tools/call" {
		s.calls.Add(1)
	}
	if s.before != nil && s.before(r, req.Method) {
		w.WriteHeader(503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var result any
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", fmt.Sprint(s.connects.Add(1)))
		result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": struct{}{}, "resources": struct{}{}, "prompts": struct{}{}}, "serverInfo": map[string]string{"name": s.label, "version": "1"}, "instructions": s.label}
	case "ping":
		if s.noPing.Load() {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
			return
		}
		result = struct{}{}
	case "tools/list":
		result = map[string]any{"tools": []any{map[string]any{"name": s.label, "inputSchema": map[string]string{"type": "object"}}}}
	case "prompts/list":
		result = map[string]any{"prompts": []any{map[string]string{"name": s.label}}}
	case "resources/list":
		result = map[string]any{"resources": []any{map[string]string{"name": s.label, "uri": "test://" + s.label}}}
	case "tools/call", "prompts/get", "resources/read":
		result = map[string]any{"content": []any{map[string]string{"type": "text", "text": s.label}}}
	default:
		http.Error(w, "unexpected method", 400)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func testManager(t *testing.T, s *testMCP, disable bool) *Manager {
	t.Helper()
	timeout := 1
	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{
		"same": {Type: config.MCPHttp, URL: s.url, DisableStandaloneSSE: disable, Timeout: 1, ToolTimeout: &timeout},
	}})
	mgr := NewManager(cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		require.NoError(t, mgr.Close(ctx))
	})
	mgr.Start(t.Context())
	return mgr
}

func ready(t *testing.T, mgr *Manager) *ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, mgr.WaitForInit(ctx))
	state := mgr.GetStates()["same"]
	require.NoError(t, state.Error)
	require.Equal(t, StateConnected, state.State)
	return state.Client
}

func TestManagerWorkspaceIsolationAndHTTPStreams(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := newTestMCP(t, "alpha", func(r *http.Request, method string) bool {
		if method == "initialize" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return true
			}
		}
		return false
	})
	first := testManager(t, a, false)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("not initializing")
	}
	b := newTestMCP(t, "beta", nil)
	second := testManager(t, b, true)
	ready(t, second)
	select {
	case <-first.ready:
		t.Fatal("unrelated workspace signalled readiness")
	default:
	}
	close(release)
	ready(t, first)
	require.EqualValues(t, 1, a.gets.Load())
	require.Zero(t, b.gets.Load())
	for mgr, label := range map[*Manager]string{first: "alpha", second: "beta"} {
		state := mgr.GetStates()["same"]
		require.Equal(t, label, state.Client.InitializeResult().Instructions)
		require.Equal(t, label, mgr.Tools()["same"][0].Name)
		require.Equal(t, label, state.Prompts[0].Name)
		require.Equal(t, label, state.Resources[0].Name)
	}
	events := second.SubscribeEvents(t.Context())
	require.NoError(t, first.DisableSingle("same"))
	require.Empty(t, first.Tools())
	require.NoError(t, first.Close(t.Context()))
	require.NoError(t, second.RefreshResources(t.Context(), "same"))
	select {
	case ev := <-events:
		require.Equal(t, StateConnected, ev.Payload.State)
	case <-time.After(time.Second):
		t.Fatal("lost workspace subscription")
	}
	result, err := second.RunTool(t.Context(), "same", "beta", "{}")
	require.NoError(t, err)
	require.Equal(t, "beta", result.Content)
}

func TestManagerCancelledPingKeepsSession(t *testing.T) {
	started := make(chan struct{})
	var first atomic.Bool
	s := newTestMCP(t, "ok", func(r *http.Request, method string) bool {
		if method == "ping" && first.CompareAndSwap(false, true) {
			close(started)
			<-r.Context().Done()
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	original := ready(t, mgr)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := mgr.getOrRenewClient(ctx, "same"); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("ping did not start")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	next, err := mgr.getOrRenewClient(t.Context(), "same")
	require.NoError(t, err)
	require.Same(t, original, next)
	require.EqualValues(t, 1, s.connects.Load())
}

func TestManagerConcurrentRenewal(t *testing.T) {
	const callers = 8
	var pinged atomic.Int32
	all := make(chan struct{})
	s := newTestMCP(t, "ok", func(r *http.Request, method string) bool {
		if method == "ping" && r.Header.Get("Mcp-Session-Id") == "1" {
			if pinged.Add(1) == callers {
				close(all)
			}
			select {
			case <-all:
			case <-r.Context().Done():
			}
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	ready(t, mgr)
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() { _, err := mgr.RunTool(t.Context(), "same", "ok", "{}"); errs <- err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 2, s.connects.Load())
	require.EqualValues(t, callers, s.calls.Load())
}

func TestManagerRefreshRetriesOnlyTimedOutList(t *testing.T) {
	var stall atomic.Bool
	s := newTestMCP(t, "ok", func(r *http.Request, method string) bool {
		if method == "tools/list" && stall.CompareAndSwap(true, false) {
			<-r.Context().Done()
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	original := ready(t, mgr)
	stall.Store(true)
	err := mgr.RefreshTools(t.Context(), "same")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "tools/list")
	require.Same(t, original, mgr.GetStates()["same"].Client)
	require.Len(t, mgr.Tools()["same"], 1)
	_, err = mgr.RunTool(t.Context(), "same", "ok", "{}")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return s.lists.Load() == 3 }, 2*time.Second, 5*time.Millisecond)
	require.EqualValues(t, 1, s.calls.Load())
	require.EqualValues(t, 1, s.connects.Load())
}

func TestManagerToolBudgetAndCancellation(t *testing.T) {
	s := newTestMCP(t, "ok", func(r *http.Request, method string) bool {
		if method == "tools/call" {
			<-r.Context().Done()
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	ready(t, mgr)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	_, err := mgr.RunTool(ctx, "same", "ok", "{}")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "tools/call")
	require.NoError(t, ctx.Err())
	require.EqualValues(t, 1, s.calls.Load())
}

func TestSSETransportUnaffectedByHTTPOption(t *testing.T) {
	tr, err := createTransport(t.Context(), config.MCPConfig{Type: config.MCPSSE, URL: "http://localhost/sse", DisableStandaloneSSE: true}, nil)
	require.NoError(t, err)
	require.IsType(t, &sdk.SSEClientTransport{}, tr)
}

func TestManagerFirstListRecoversWithoutToolCall(t *testing.T) {
	var stalled atomic.Bool
	s := newTestMCP(t, "recovered", func(r *http.Request, method string) bool {
		if method == "tools/list" && stalled.CompareAndSwap(false, true) {
			<-r.Context().Done()
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	ready(t, mgr)
	require.Eventually(t, func() bool { return len(mgr.Tools()["same"]) == 1 }, 4*time.Second, 10*time.Millisecond)
	require.EqualValues(t, 2, s.lists.Load())
	require.Zero(t, s.calls.Load())
}

func TestManagerDisableDuringInitialization(t *testing.T) {
	started := make(chan struct{})
	s := newTestMCP(t, "disabled", func(r *http.Request, method string) bool {
		if method == "tools/list" {
			close(started)
			<-r.Context().Done()
			return true
		}
		return false
	})
	mgr := testManager(t, s, true)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("missing discovery request")
	}
	require.NoError(t, mgr.DisableSingle("same"))
	require.NoError(t, mgr.WaitForInit(ctx))
	require.Empty(t, mgr.Tools())
	require.Equal(t, StateDisabled, mgr.GetStates()["same"].State)
}

func TestManagerMissingPingDoesNotReconnect(t *testing.T) {
	s := newTestMCP(t, "ok", nil)
	s.noPing.Store(true)
	mgr := testManager(t, s, true)
	original := ready(t, mgr)
	sess, err := mgr.getOrRenewClient(t.Context(), "same")
	require.NoError(t, err)
	require.Same(t, original, sess)
	require.EqualValues(t, 1, s.connects.Load())
}
