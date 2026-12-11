package mcp

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/pkg/browser"

	"github.com/xiehqing/hiagent-core/internal/config"
)

type remoteTransport struct {
	ctx      context.Context
	endpoint *url.URL
	headers  map[string]string
	oauth    *config.MCPOAuthConfig
	openURL  func(string) error

	mu         sync.Mutex
	handler    *auth.AuthorizationCodeHandler
	cancelAuth context.CancelFunc
	version    uint64
}

func remoteHTTPClient(ctx context.Context, m config.MCPConfig, resolver config.VariableResolver) (*http.Client, error) {
	endpoint, err := url.Parse(m.URL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.User != nil {
		return nil, fmt.Errorf("invalid remote MCP URL")
	}
	transport := &remoteTransport{ctx: ctx, endpoint: endpoint, headers: m.ResolvedHeaders(), openURL: browser.OpenURL}
	if m.OAuth != nil {
		if !secureOAuthURL(endpoint) {
			return nil, fmt.Errorf("MCP OAuth requires HTTPS or a loopback HTTP endpoint")
		}
		for header := range transport.headers {
			if strings.EqualFold(header, "Authorization") {
				return nil, fmt.Errorf("MCP OAuth and a configured Authorization header cannot be used together")
			}
		}
		cfg := *m.OAuth
		if cfg.ClientSecret != "" {
			if cfg.ClientID == "" {
				return nil, fmt.Errorf("MCP OAuth client_secret requires client_id")
			}
			cfg.ClientSecret, err = resolver.ResolveValue(cfg.ClientSecret)
			if err != nil {
				return nil, fmt.Errorf("resolve MCP OAuth client secret: %w", err)
			}
		}
		if cfg.CallbackPort < 0 || cfg.CallbackPort > 65535 {
			return nil, fmt.Errorf("invalid MCP OAuth callback port")
		}
		transport.oauth = &cfg
	}
	return &http.Client{Transport: transport}, nil
}

func secureOAuthURL(u *url.URL) bool {
	ip := net.ParseIP(u.Hostname())
	return u.Host != "" && u.User == nil && (u.Scheme == "https" ||
		(u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback())))
}

func (t *remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.endpoint.Scheme || !strings.EqualFold(req.URL.Host, t.endpoint.Host) {
		return http.DefaultTransport.RoundTrip(req)
	}

	request := req.Clone(req.Context())
	for key, value := range t.headers {
		request.Header.Set(key, value)
	}
	if t.oauth == nil {
		return http.DefaultTransport.RoundTrip(request)
	}

	version, err := t.setToken(request)
	if err != nil {
		if request.Body != nil {
			request.Body.Close()
		}
		return nil, err
	}
	resp, err := http.DefaultTransport.RoundTrip(request)
	if err != nil || !needsAuthorization(resp) {
		return resp, err
	}
	if req.Body != nil && req.GetBody == nil {
		return resp, nil
	}

	t.mu.Lock()
	if version == t.version {
		err = t.authorize(request, resp)
	} else {
		resp.Body.Close()
	}
	t.mu.Unlock()
	if err != nil {
		return nil, err
	}

	retry := req.Clone(req.Context())
	retry.Header = request.Header.Clone()
	if req.Body != nil {
		retry.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	_, err = t.setToken(retry)
	if err != nil {
		if retry.Body != nil {
			retry.Body.Close()
		}
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(retry)
}

func needsAuthorization(resp *http.Response) bool {
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return false
	}
	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if err != nil {
		return false
	}
	for _, challenge := range challenges {
		if challenge.Scheme == "bearer" && (resp.StatusCode == http.StatusUnauthorized || challenge.Params["error"] == "insufficient_scope") {
			return true
		}
	}
	return false
}

func (t *remoteTransport) setToken(req *http.Request) (uint64, error) {
	t.mu.Lock()
	handler, version := t.handler, t.version
	t.mu.Unlock()
	if handler == nil {
		return version, nil
	}
	// Each handler is authorized once, before publication. Its token source
	// serializes refreshes internally.
	source, err := handler.TokenSource(req.Context())
	if err != nil {
		return version, err
	}
	if source == nil {
		return version, nil
	}
	token, err := source.Token()
	if err != nil {
		// An expired or revoked refresh token can be replaced through the
		// usual bearer challenge on this request.
		req.Header.Del("Authorization")
		return version, nil
	}
	token.SetAuthHeader(req)
	return version, nil
}

func (t *remoteTransport) authorize(req *http.Request, resp *http.Response) error {
	defer resp.Body.Close()
	if err := req.Context().Err(); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(t.oauth.CallbackPort)))
	if err != nil {
		return fmt.Errorf("listen for MCP OAuth callback: %w", err)
	}
	defer listener.Close()

	redirect := "http://" + listener.Addr().String() + "/callback"
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL: redirect,
		Client:      &http.Client{Timeout: 15 * time.Second},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return receiveAuthorizationCode(ctx, listener, args.URL, t.openURL)
		},
	}
	if t.oauth.ClientID == "" {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "HiAgent",
				RedirectURIs:            []string{redirect},
				TokenEndpointAuthMethod: "none",
			},
		}
	} else {
		cfg.PreregisteredClient = &oauthex.ClientCredentials{ClientID: t.oauth.ClientID}
		if t.oauth.ClientSecret != "" {
			cfg.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: t.oauth.ClientSecret}
		}
	}
	handler, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		return err
	}
	// The SDK's refresh source retains the authorization context. Keep it
	// tied to the connection after the triggering request has completed.
	authCtx, cancel := context.WithCancel(t.ctx)
	stop := context.AfterFunc(req.Context(), cancel)
	err = handler.Authorize(authCtx, req, resp)
	stop()
	if err != nil {
		cancel()
		return fmt.Errorf("authorize remote MCP: %w", err)
	}
	if err := req.Context().Err(); err != nil {
		cancel()
		return err
	}
	if t.cancelAuth != nil {
		t.cancelAuth()
	}
	t.cancelAuth = cancel
	t.handler = handler
	t.version++
	return nil
}

func receiveAuthorizationCode(ctx context.Context, listener net.Listener, authorizationURL string, open func(string) error) (*auth.AuthorizationResult, error) {
	u, err := url.Parse(authorizationURL)
	if err != nil || !secureOAuthURL(u) {
		return nil, fmt.Errorf("invalid MCP OAuth authorization URL")
	}
	state := u.Query().Get("state")
	result := make(chan *auth.AuthorizationResult, 1)
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		if state == "" || values.Get("state") != state {
			http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
			return
		}
		code := values.Get("code")
		if code == "" {
			http.Error(w, "MCP authorization was denied or failed. You can close this window.", http.StatusBadRequest)
		} else {
			fmt.Fprint(w, "MCP authorization received. You can close this window.")
		}
		once.Do(func() { result <- &auth.AuthorizationResult{Code: code, State: state} })
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(shutdownCtx) != nil {
			_ = server.Close()
		}
	}()
	if err := open(u.String()); err != nil {
		return nil, fmt.Errorf("open browser for MCP OAuth: %w", err)
	}
	select {
	case reply := <-result:
		if reply.Code == "" {
			return nil, fmt.Errorf("MCP OAuth authorization was denied or failed")
		}
		return reply, nil
	case err := <-served:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
