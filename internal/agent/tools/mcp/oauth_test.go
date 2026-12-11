package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
)

func TestRemoteOAuthBrowserFlow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issuer := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource": issuer + "/mcp", "authorization_servers": []string{issuer},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issuer := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/token", "response_types_supported": []string{"code"},
			"code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("grant_type") == "refresh_token" {
			assert.Equal(t, "sample-refresh", r.FormValue("refresh_token"))
			fmt.Fprint(w, `{"access_token":"refreshed-token","token_type":"Bearer","expires_in":3600}`)
			return
		}
		assert.Equal(t, "sample-code", r.FormValue("code"))
		assert.NotEmpty(t, r.FormValue("code_verifier"))
		assert.Equal(t, "http://"+r.Host+"/mcp", r.FormValue("resource"))
		fmt.Fprint(w, `{"access_token":"sample-token","refresh_token":"sample-refresh","token_type":"Bearer","expires_in":3600}`)
	})
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "original request", string(data))
		assert.Equal(t, "custom header", r.Header.Get("X-Test"))
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="http://%s/.well-known/oauth-protected-resource/mcp"`, r.Host))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, r.Header.Get("Authorization"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	settings := config.MCPConfig{
		URL: server.URL + "/mcp", OAuth: &config.MCPOAuthConfig{ClientID: "test-client"},
		Headers: map[string]string{"X-Test": "custom header"},
	}
	client, err := remoteHTTPClient(t.Context(), settings, nil)
	require.NoError(t, err)
	opens := 0
	transport := client.Transport.(*remoteTransport)
	transport.openURL = func(rawURL string) error {
		opens++
		browserURL, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		args := browserURL.Query()
		assert.Equal(t, "S256", args.Get("code_challenge_method"))
		assert.NotEmpty(t, args.Get("code_challenge"))
		redirect, err := url.Parse(args.Get("redirect_uri"))
		if err != nil {
			return err
		}
		for _, state := range []string{"incorrect-state", args.Get("state")} {
			redirect.RawQuery = url.Values{"state": {state}, "code": {"sample-code"}}.Encode()
			response, err := http.Get(redirect.String())
			if err != nil {
				return err
			}
			if state == "incorrect-state" {
				assert.Equal(t, http.StatusBadRequest, response.StatusCode)
			} else {
				assert.Equal(t, http.StatusOK, response.StatusCode)
			}
			response.Body.Close()
		}
		return nil
	}
	for _, expected := range []string{"Bearer sample-token", "Bearer refreshed-token"} {
		ctx, cancel := context.WithCancel(t.Context())
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, settings.URL, strings.NewReader("original request"))
		require.NoError(t, err)
		response, err := client.Do(request)
		if err != nil {
			cancel()
		}
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		cancel()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode)
		require.Equal(t, expected, string(body))

		source, err := transport.handler.TokenSource(t.Context())
		require.NoError(t, err)
		token, err := source.Token()
		require.NoError(t, err)
		token.Expiry = time.Now().Add(-time.Minute)
	}
	require.Equal(t, 1, opens)
}
