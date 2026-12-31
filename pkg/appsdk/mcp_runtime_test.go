package appsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPRuntimeWorkspaceBindings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// Both apps use the same configured MCP name, different endpoints and
	// different tool names. Capture the actual payload received by the model.
	start := func(label string, disable bool) (*App, *atomic.Int32) {
		t.Helper()
		gets := new(atomic.Int32)
		server := mcp.NewServer(&mcp.Implementation{Name: label, Version: "1"}, &mcp.ServerOptions{Instructions: "instruction-" + label})
		mcp.AddTool(server, &mcp.Tool{Name: label}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return nil, nil, nil
		})
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, label, r.Header.Get("X-Test"))
			if r.Method == http.MethodGet {
				gets.Add(1)
			}
			handler.ServeHTTP(w, r)
		}))
		t.Cleanup(remote.Close)
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload, err := io.ReadAll(r.Body)
			if !assert.NoError(t, err) {
				return
			}
			body := string(payload)
			if strings.Contains(body, "mcp_shared_") {
				assert.Contains(t, body, "mcp_shared_"+label)
				assert.Contains(t, body, "instruction-"+label)
				other := "alpha"
				if label == other {
					other = "beta"
				}
				assert.NotContains(t, body, "instruction-"+other)
				assert.NotContains(t, body, "mcp_shared_"+other)
				writeSDKTestReply(w, "tools-"+label)
				return
			}
			if strings.Contains(body, "\"stream\":true") {
				writeSDKTestReply(w, "no tools")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"title","object":"chat.completion","model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"title"},"finish_reason":"stop"}]}`)
		}))
		t.Cleanup(model.Close)
		cfg := MCPConfig{Type: MCPTypeHTTP, URL: remote.URL, Headers: map[string]string{"X-Test": label}}
		opt := WithMCPServer("shared", cfg)
		if disable {
			cfg.DisableStandaloneSSE = true
			cfg.ToolTimeout = new(20)
			opt = WithMCPServers(map[string]MCPConfig{"shared": cfg})
		}
		app := newSDKTestApp(t, ctx, model.URL, opt)
		if disable {
			*cfg.ToolTimeout = 1
			require.Equal(t, 20, *app.AppInstance.Config().MCP["shared"].ToolTimeout)
		}
		return app, gets
	}
	a, getsA := start("alpha", false)
	b, getsB := start("beta", true)
	run := func(app *App, label string) {
		t.Helper()
		result, err := app.SubmitMessage(ctx, "Which tools?", label, false)
		require.NoError(t, err)
		require.Equal(t, "tools-"+label, result.Response.Content.Text())
	}
	run(a, "alpha")
	run(b, "beta")
	require.EqualValues(t, 1, getsA.Load())
	require.Zero(t, getsB.Load())
	require.NoError(t, a.AppInstance.MCP.Close(ctx))
	require.NoError(t, b.AppInstance.InitCoderAgent(ctx))
	run(b, "beta")
	require.Zero(t, getsB.Load())
}

func TestMCPConfigCompatibility(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    time.Duration
		disable bool
	}{
		{`{"type":"http","timeout":45}`, 10 * time.Minute, false},
		{`{"type":"http","timeout":45,"tool_timeout":0}`, 0, false},
		{`{"type":"http","timeout":45,"tool_timeout":120,"disable_standalone_sse":true}`, 120 * time.Second, true},
	} {
		var cfg MCPConfig
		require.NoError(t, json.Unmarshal([]byte(tc.raw), &cfg))
		internal := internalMCPConfig(cfg)
		require.Equal(t, tc.want, internal.GetToolTimeout())
		require.Equal(t, 45*time.Second, internal.ConnectionTimeout())
		require.Equal(t, tc.disable, internal.DisableStandaloneSSE)
		data, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.JSONEq(t, tc.raw, string(data))
	}
}
