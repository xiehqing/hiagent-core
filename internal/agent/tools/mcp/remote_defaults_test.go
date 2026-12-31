package mcp

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
)

func TestRemoteMCPDefaults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "HiAgent-MCP/1.0", r.UserAgent())
		assert.Equal(t, "custom", r.Header.Get("X-Test"))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := config.MCPConfig{Type: config.MCPSSE, URL: srv.URL, Headers: map[string]string{"X-Test": "custom"}}
	client, err := remoteHTTPClient(t.Context(), cfg, nil)
	require.NoError(t, err)
	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	resp.Body.Close()
	require.NotContains(t, cfg.Headers, "User-Agent")

	require.Equal(t, 45*time.Second, cfg.ConnectionTimeout())
	cfg.OAuth = &config.MCPOAuthConfig{}
	require.Equal(t, 2*time.Minute, cfg.ConnectionTimeout())
	cfg.Timeout = 20
	require.Equal(t, 20*time.Second, cfg.ConnectionTimeout())
}
