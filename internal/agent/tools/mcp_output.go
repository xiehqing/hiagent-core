package tools

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxInlineMCPOutput  = 32 * 1024
	maxInlineToolOutput = 256 * 1024
	outputExcerptBytes  = 4 * 1024
)

func limitMCPOutput(dataDir, output string) (string, error) {
	return limitTextOutput(dataDir, "mcp-output", "MCP output", output, maxInlineMCPOutput)
}

// LimitToolOutput bounds text from tools before it is passed to the model.
func LimitToolOutput(dataDir, output string) (string, error) {
	return limitTextOutput(dataDir, "tool-output", "tool output", output, maxInlineToolOutput)
}

func limitTextOutput(dataDir, subdir, label, output string, limit int) (string, error) {
	if len(output) <= limit {
		return output, nil
	}

	head, tail := outputExcerptBytes, len(output)-outputExcerptBytes
	for head > 0 && !utf8.RuneStart(output[head]) {
		head--
	}
	for tail < len(output) && !utf8.RuneStart(output[tail]) {
		tail++
	}
	path, err := writeFullOutput(dataDir, subdir, output)
	note := fmt.Sprintf("Full %s (%d bytes) saved to %q. Use the view tool with a line offset and limit to read it.", label, len(output), path)
	if err != nil {
		note = fmt.Sprintf("Full %s (%d bytes) could not be saved.", label, len(output))
	}
	return fmt.Sprintf("%s\n\n%s\n\n[... %d bytes omitted ...]\n\n%s", note,
		strings.ToValidUTF8(output[:head], "�"), tail-head, strings.ToValidUTF8(output[tail:], "�")), err
}

func writeFullOutput(dataDir, subdir, output string) (string, error) {
	if dataDir == "" {
		return "", errors.New("data directory is not configured")
	}
	dir, err := filepath.Abs(filepath.Join(dataDir, subdir))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "result-*.txt")
	if err != nil {
		return "", err
	}
	_, writeErr := io.WriteString(file, output)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}
