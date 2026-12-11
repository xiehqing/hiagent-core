package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestCappedToolsSpillLargeText(t *testing.T) {
	dir := t.TempDir()
	full := strings.Repeat("大", 100_000)
	tool := fantasy.NewParallelAgentTool("sdk_echo", "Echos text",
		func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			resp := fantasy.NewMediaResponse([]byte("original media"), "audio/wav")
			resp.Content = full
			resp.Metadata = "metadata"
			resp.StopTurn = true
			return resp, nil
		})
	a := NewSessionAgent(SessionAgentOptions{Tools: []fantasy.AgentTool{tool}, DataDirectory: dir}).(*sessionAgent)
	wrapped := a.toolsWithCache()[0]
	require.True(t, wrapped.Info().Parallel)
	resp, err := wrapped.Run(t.Context(), fantasy.ToolCall{Name: tool.Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, resp.StopTurn)
	require.Equal(t, "metadata", resp.Metadata)
	require.Equal(t, []byte("original media"), resp.Data)
	require.True(t, utf8.ValidString(resp.Content))
	path := requireSpilledFile(t, dir, full)
	require.Contains(t, resp.Content, path)
	require.Less(t, len(resp.Content), 10*1024)
}

func TestCappedToolPreservesErrorIdentity(t *testing.T) {
	dir := t.TempDir()
	full := strings.Repeat("large error ", 26_000)
	cause := errors.New(full)
	tool := fantasy.NewAgentTool("sdk_error", "Fails",
		func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.ToolResponse{}, cause
		})
	_, err := (cappedTool{AgentTool: tool, dataDir: dir}).Run(t.Context(), fantasy.ToolCall{Name: "sdk_error", Input: "{}"})
	require.ErrorIs(t, err, cause)
	require.Contains(t, err.Error(), requireSpilledFile(t, dir, full))
}

func requireSpilledFile(t *testing.T, dir, full string) string {
	t.Helper()
	outputDir := filepath.Join(dir, "tool-output")
	files, err := os.ReadDir(outputDir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	path := filepath.Join(outputDir, files[0].Name())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, full, string(data))
	return path
}
