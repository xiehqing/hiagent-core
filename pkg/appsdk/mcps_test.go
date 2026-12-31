package appsdk

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPConnectivityHeaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"default", nil, "HiAgent-MCP/1.0"},
		{"custom", map[string]string{"user-agent": "MyApp/2.0"}, "MyApp/2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.want, r.UserAgent())
				handler.ServeHTTP(w, r)
			}))
			defer httpServer.Close()

			result, err := TestMCPConnectivity(t.Context(), MCPConfig{
				Type: MCPTypeHTTP, URL: httpServer.URL, Headers: tc.headers,
			})
			require.NoError(t, err)
			require.True(t, result.Connected)
		})
	}
}

func TestMCPTimeout(t *testing.T) {
	require.Equal(t, 45*time.Second, mcpTimeout(MCPConfig{}))
	require.Equal(t, 15*time.Second, mcpTimeout(MCPConfig{Timeout: 15}))
}
