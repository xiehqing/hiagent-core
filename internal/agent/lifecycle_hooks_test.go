package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/agent/tools"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/hooks"
	"github.com/xiehqing/hiagent-core/internal/permission"
)

func TestToolLifecycleHooksObservePermissionAndOutcome(t *testing.T) {
	dir := t.TempDir()
	events := make(hooks.Events)
	for _, event := range []string{
		hooks.EventPermissionRequest, hooks.EventPermissionDecision, hooks.EventPostToolUse, hooks.EventPostToolUseFailure,
	} {
		events[event] = hooks.NewRunner([]config.HookConfig{{
			// Observer hooks may return a decision without affecting the tool.
			Command: fmt.Sprintf("cat > %q && echo '{\"decision\":\"deny\"}'", filepath.Join(dir, event)),
		}}, dir, dir)
	}

	permissions := permission.NewPermissionService(dir, true, nil)
	inner := fantasy.NewAgentTool("example", "Example", func(ctx context.Context, input struct{ Fail bool }, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		allowed, err := permissions.Request(ctx, permission.CreatePermissionRequest{
			SessionID: tools.GetSessionFromContext(ctx), ToolCallID: call.ID, ToolName: call.Name, Action: "execute",
		})
		if !allowed || err != nil {
			return fantasy.NewTextErrorResponse("not allowed"), err
		}
		if input.Fail {
			return fantasy.NewTextErrorResponse("tool failed"), nil
		}
		return fantasy.NewTextResponse("tool succeeded"), nil
	})
	wrapped := wrapToolsWithHooks([]fantasy.AgentTool{inner}, events, false)[0]
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "session")
	response, err := wrapped.Run(ctx, fantasy.ToolCall{ID: "first", Name: "example", Input: "{}"})
	require.NoError(t, err)
	require.False(t, response.IsError)
	response, err = wrapped.Run(ctx, fantasy.ToolCall{ID: "second", Name: "example", Input: `{"Fail":true}`})
	require.NoError(t, err)
	require.True(t, response.IsError)

	for event, status := range map[string]string{
		hooks.EventPermissionRequest:  "requested",
		hooks.EventPermissionDecision: "granted",
		hooks.EventPostToolUse:        "succeeded",
		hooks.EventPostToolUseFailure: "failed",
	} {
		data, err := os.ReadFile(filepath.Join(dir, event))
		require.NoError(t, err)
		var payload hooks.Payload
		require.NoError(t, json.Unmarshal(data, &payload))
		require.Equal(t, event, payload.Event)
		require.Equal(t, "session", payload.SessionID)
		require.NotNil(t, payload.Details)
		require.Equal(t, status, payload.Details.Status)
	}
}
