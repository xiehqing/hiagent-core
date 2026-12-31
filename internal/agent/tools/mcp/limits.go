package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/xiehqing/hiagent-core/internal/config"
)

// RequestLimits applies a fresh budget to each RPC, including those sent by
// one-shot SDK inspections. A shorter deadline from the caller always wins.
func RequestLimits(name string, cfg config.MCPConfig) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var limit time.Duration
			switch method {
			case "tools/list", "prompts/list", "resources/list":
				limit = cfg.ConnectionTimeout()
			case "tools/call", "resources/read", "prompts/get":
				limit = cfg.GetToolTimeout()
			}
			if limit <= 0 {
				return next(ctx, method, req)
			}
			cause := fmt.Errorf("MCP server %q did not answer %s within %s: %w", name, method, limit, context.DeadlineExceeded)
			limited, cancel := context.WithTimeoutCause(ctx, limit, cause)
			defer cancel()
			result, err := next(limited, method, req)
			if context.Cause(limited) == cause {
				return nil, cause
			}
			return result, err
		}
	}
}

// WithCancellableWrites bounds writes on stdio pipes. Other transports
// retain their concrete connection type for SDK notification negotiation.
func WithCancellableWrites(transport mcp.Transport) mcp.Transport {
	if cmd, ok := transport.(*mcp.CommandTransport); ok {
		return stdioTransport{cmd}
	}
	return transport
}

// A blocked pipe write cannot be cancelled halfway
// through a JSON message without corrupting the stream.
type stdioTransport struct{ *mcp.CommandTransport }

func (t stdioTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.CommandTransport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &stdioConn{Connection: conn, writing: make(chan struct{}, 1)}, nil
}

type stdioConn struct {
	mcp.Connection
	writing chan struct{}
}

func (c *stdioConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	select {
	case c.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-c.writing }()
		if err := ctx.Err(); err != nil {
			result <- err
			return
		}
		err := c.Connection.Write(ctx, msg)
		result <- err
		// A write that completed after its caller left may still start work
		// on the server. Follow it immediately with its cancellation.
		req, ok := msg.(*jsonrpc.Request)
		if err == nil && ctx.Err() != nil && ok && req.IsCall() {
			params, marshalErr := json.Marshal(mcp.CancelledParams{RequestID: req.ID.Raw(), Reason: ctx.Err().Error()})
			if marshalErr == nil {
				_ = c.Connection.Write(context.WithoutCancel(ctx), &jsonrpc.Request{Method: "notifications/cancelled", Params: params})
			}
		}
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
