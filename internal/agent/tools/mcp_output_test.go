package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestLimitMCPOutput(t *testing.T) {
	dir := t.TempDir()
	short, err := limitMCPOutput(dir, "unaltered")
	require.NoError(t, err)
	require.Equal(t, "unaltered", short)
	require.NoDirExists(t, filepath.Join(dir, "mcp-output"))

	full := "start " + strings.Repeat("答", maxInlineMCPOutput) + " end"
	preview, err := limitMCPOutput(dir, full)
	require.NoError(t, err)
	require.True(t, utf8.ValidString(preview))
	require.Less(t, len(preview), maxInlineMCPOutput)
	require.Contains(t, preview, "start ")
	require.Contains(t, preview, " end")
	entries, err := os.ReadDir(filepath.Join(dir, "mcp-output"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	path := filepath.Join(dir, "mcp-output", entries[0].Name())
	require.Contains(t, preview, path)
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, full, string(saved))

	preview, err = limitMCPOutput(path, full)
	require.Error(t, err)
	require.Contains(t, preview, "could not be saved")
	require.Less(t, len(preview), maxInlineMCPOutput)
}
