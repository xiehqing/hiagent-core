package mcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
)

func TestRequestLimitsByMethod(t *testing.T) {
	cfg := config.MCPConfig{Timeout: 12, ToolTimeout: new(70)}
	check := func(ctx context.Context, method string, want time.Duration) {
		t.Helper()
		wrapper := RequestLimits("example", cfg)
		_, err := wrapper(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			deadline, ok := ctx.Deadline()
			if want == 0 {
				require.False(t, ok)
			} else {
				require.True(t, ok)
				require.WithinDuration(t, time.Now().Add(want), deadline, time.Second)
			}
			return nil, nil
		})(ctx, method, nil)
		require.NoError(t, err)
	}
	for _, method := range []string{"tools/list", "prompts/list", "resources/list"} {
		check(context.Background(), method, 12*time.Second)
	}
	for _, method := range []string{"tools/call", "prompts/get", "resources/read"} {
		check(context.Background(), method, 70*time.Second)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	check(ctx, "tools/call", 3*time.Second)
	cfg.ToolTimeout = new(0)
	check(context.Background(), "tools/call", 0)
}

type stalledPipe struct {
	mcp.Connection
	entered   chan struct{}
	unblock   chan struct{}
	cancelled chan *jsonrpc.Request
}

func (p *stalledPipe) Write(_ context.Context, msg jsonrpc.Message) error {
	req := msg.(*jsonrpc.Request)
	if req.Method == "notifications/cancelled" {
		p.cancelled <- req
		return nil
	}
	close(p.entered)
	<-p.unblock
	return nil
}

func TestStdioLateWriteSendsCancellation(t *testing.T) {
	pipe := &stalledPipe{entered: make(chan struct{}), unblock: make(chan struct{}), cancelled: make(chan *jsonrpc.Request, 1)}
	conn := &stdioConn{Connection: pipe, writing: make(chan struct{}, 1)}
	id, err := jsonrpc.MakeID("late")
	require.NoError(t, err)
	req := &jsonrpc.Request{ID: id, Method: "tools/call"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- conn.Write(ctx, req) }()
	<-pipe.entered
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		close(pipe.unblock)
		t.Fatal("timeout waiting for pipe cancellation")
	}
	require.ErrorIs(t, conn.Write(ctx, req), context.Canceled)
	close(pipe.unblock)
	select {
	case msg := <-pipe.cancelled:
		var params mcp.CancelledParams
		require.NoError(t, json.Unmarshal(msg.Params, &params))
		require.Equal(t, "late", params.RequestID)
	case <-time.After(time.Second):
		t.Fatal("missing late cancellation")
	}
}
