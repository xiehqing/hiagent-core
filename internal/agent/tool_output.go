package agent

import (
	"context"
	"log/slog"

	"charm.land/fantasy"

	"github.com/xiehqing/hiagent-core/internal/agent/tools"
)

type cappedTool struct {
	fantasy.AgentTool
	dataDir string
}

func (t cappedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	response, err := t.AgentTool.Run(ctx, call)
	response.Content = t.limit(call.Name, response.Content)
	if err != nil {
		text := err.Error()
		if excerpt := t.limit(call.Name, text); excerpt != text {
			err = cappedToolError{cause: err, text: excerpt}
		}
	}
	return response, err
}

func (t cappedTool) limit(toolName, text string) string {
	excerpt, err := tools.LimitToolOutput(t.dataDir, text)
	if err != nil {
		slog.Warn("Could not save full tool output", "tool", toolName, "error", err)
	}
	return excerpt
}

type cappedToolError struct {
	cause error
	text  string
}

func (e cappedToolError) Error() string { return e.text }
func (e cappedToolError) Unwrap() error { return e.cause }
