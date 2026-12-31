package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/semaphore"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
)

// Manager owns one App's MCP clients. The map and each server's published
// state are protected by mu. No network calls run with mu held.
type Manager struct {
	cfg     *config.ConfigStore
	mu      sync.RWMutex
	servers map[string]*server
	broker  *pubsub.Broker[Event]
	ready   chan struct{}
	start   sync.Once
	closed  bool
}

// A new registration gets a new server pointer, even for the same name.
// Late replies from a previous registration must never replace its state.
type server struct {
	name    string
	config  config.MCPConfig
	life    context.Context
	stop    context.CancelFunc
	renewal *semaphore.Weighted

	info    ClientInfo
	tools   []*Tool
	stale   map[listKind]bool
	retry   *time.Timer
	backoff time.Duration
	refresh [listCount]*semaphore.Weighted
}

func NewManager(cfg *config.ConfigStore) *Manager {
	return &Manager{
		cfg:     cfg,
		servers: make(map[string]*server),
		broker:  pubsub.NewBroker[Event](),
		ready:   make(chan struct{}),
	}
}

func (mgr *Manager) SubscribeEvents(ctx context.Context) <-chan pubsub.Event[Event] {
	return mgr.broker.Subscribe(ctx)
}

// GetStates returns a snapshot. Published lists are immutable.
func (mgr *Manager) GetStates() map[string]ClientInfo {
	if mgr == nil {
		return nil
	}
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	result := make(map[string]ClientInfo, len(mgr.servers))
	for name, s := range mgr.servers {
		result[name] = s.info
	}
	return result
}

func (mgr *Manager) Tools() map[string][]*Tool {
	if mgr == nil {
		return nil
	}
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	result := make(map[string][]*Tool)
	for name, s := range mgr.servers {
		if len(s.tools) > 0 {
			result[name] = s.tools
		}
	}
	return result
}

// Start schedules initialization once. An empty workspace is ready immediately.
func (mgr *Manager) Start(ctx context.Context) {
	mgr.start.Do(func() {
		var wg sync.WaitGroup
		for name, cfg := range mgr.cfg.Config().MCP {
			s := mgr.replace(name, cfg)
			if s == nil || cfg.Disabled {
				continue
			}
			wg.Go(func() {
				defer func() {
					if r := recover(); r != nil {
						mgr.fail(s, fmt.Errorf("initializing MCP server: %v", r))
					}
				}()
				if err := mgr.connect(ctx, s); err != nil {
					slog.Debug("Failed to initialize MCP client", "name", name, "error", err)
				}
			})
		}
		go func() { wg.Wait(); close(mgr.ready) }()
	})
}

func (mgr *Manager) WaitForInit(ctx context.Context) error {
	select {
	case <-mgr.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (mgr *Manager) InitializeSingle(ctx context.Context, name string) error {
	cfg, ok := mgr.cfg.Config().MCP[name]
	if !ok {
		return fmt.Errorf("mcp %q not found in configuration", name)
	}
	s := mgr.replace(name, cfg)
	if s == nil {
		return context.Canceled
	}
	if cfg.Disabled {
		return nil
	}
	return mgr.connect(ctx, s)
}

func (mgr *Manager) DisableSingle(name string) error {
	if mgr.replace(name, config.MCPConfig{Disabled: true}) == nil {
		return context.Canceled
	}
	return nil
}

func (mgr *Manager) replace(name string, cfg config.MCPConfig) *server {
	mgr.mu.Lock()
	if mgr.closed {
		mgr.mu.Unlock()
		return nil
	}
	old := mgr.servers[name]
	life, stop := context.WithCancel(context.Background())
	s := &server{
		name:    name,
		config:  cfg,
		life:    life,
		stop:    stop,
		renewal: semaphore.NewWeighted(1),
		info:    ClientInfo{Name: name, State: StateStarting},
	}
	for kind := range s.refresh {
		s.refresh[kind] = semaphore.NewWeighted(1)
	}
	if cfg.Disabled {
		s.info.State = StateDisabled
	}
	mgr.servers[name] = s
	mgr.publishLocked(s)
	mgr.mu.Unlock()
	if old != nil {
		old.stop()
		if old.retry != nil {
			old.retry.Stop()
		}
		closeSession(old.info.Client)
	}
	return s
}

func (mgr *Manager) publishLocked(s *server) {
	i := s.info
	mgr.broker.Publish(pubsub.UpdatedEvent, Event{Type: EventStateChanged, Name: i.Name, State: i.State, Error: i.Error, Counts: i.Counts})
}

func (mgr *Manager) fail(s *server, err error) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	if mgr.servers[s.name] != s {
		return
	}
	s.info = ClientInfo{Name: s.name, State: StateError, Error: err}
	s.tools = nil
	mgr.publishLocked(s)
}

// A connection belongs to the registration after establishment. The caller
// can still cancel both the handshake and initial discovery.
func (mgr *Manager) connect(ctx context.Context, s *server) error {
	setup, cancel := context.WithCancel(ctx)
	defer cancel()
	unlink := context.AfterFunc(s.life, cancel)
	defer unlink()
	session, err := mgr.createSession(setup, s)
	if err != nil {
		mgr.fail(s, err)
		return err
	}
	committed := false
	defer func() {
		if !committed {
			closeSession(session)
		}
	}()
	catalog, err := discover(setup, session, s.config)
	if err != nil {
		mgr.fail(s, err)
		return err
	}

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	if mgr.servers[s.name] != s {
		return context.Canceled
	}
	s.info = ClientInfo{
		Name: s.name, State: StateConnected, Client: session,
		ConnectedAt: time.Now(),
		Prompts:     catalog.prompts,
		Resources:   catalog.resources,
	}
	s.tools = catalog.tools
	s.stale = catalog.stale
	mgr.publishCatalogLocked(s)
	committed = true
	return nil
}

func (mgr *Manager) current(name string) (*server, *ClientSession) {
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	s := mgr.servers[name]
	if s == nil {
		return nil, nil
	}
	return s, s.info.Client
}

// Ping tests liveness without spending the full connection budget. A server
// that replies MethodNotFound is reachable even if it has no ping method.
func Ping(ctx context.Context, session *mcp.ClientSession, timeout time.Duration) error {
	pingCtx, cancel := context.WithTimeout(ctx, min(timeout, 10*time.Second))
	defer cancel()
	err := session.Ping(pingCtx, nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if isMethodNotFoundError(err) {
		return nil
	}
	return err
}

func (mgr *Manager) getOrRenewClient(ctx context.Context, name string) (*ClientSession, error) {
	s, client := mgr.current(name)
	if s == nil || s.config.Disabled {
		return nil, fmt.Errorf("mcp %q not available", name)
	}
	if client != nil && Ping(ctx, client.ClientSession, s.config.ConnectionTimeout()) == nil {
		return client, nil
	}
	// Only one caller replaces a broken connection. Other callers wait for
	// that attempt or their own cancellation, then use the new connection.
	if err := s.renewal.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer s.renewal.Release(1)
	mgr.mu.Lock()
	if err := ctx.Err(); err != nil {
		mgr.mu.Unlock()
		return nil, err
	}
	if mgr.servers[name] != s {
		mgr.mu.Unlock()
		return nil, context.Canceled
	}
	if s.info.Client != client && s.info.Client != nil {
		current := s.info.Client
		mgr.mu.Unlock()
		return current, nil
	}
	if client == nil || s.info.Client == nil {
		mgr.mu.Unlock()
		return nil, fmt.Errorf("mcp %q not available", name)
	}
	if s.retry != nil {
		s.retry.Stop()
		s.retry = nil
	}
	s.info = ClientInfo{Name: name, State: StateStarting}
	s.tools = nil
	mgr.publishLocked(s)
	mgr.mu.Unlock()
	closeSession(client)
	if err := mgr.connect(ctx, s); err != nil {
		return nil, err
	}
	current, session := mgr.current(name)
	if current != s || session == nil {
		return nil, context.Canceled
	}
	return session, nil
}

func closeSession(session *ClientSession) {
	if session == nil {
		return
	}
	if err := session.Close(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) && err.Error() != "signal: killed" {
		slog.Warn("Failed to close MCP client", "error", err)
	}
}

func (mgr *Manager) Close(ctx context.Context) error {
	mgr.mu.Lock()
	if mgr.closed {
		mgr.mu.Unlock()
		return nil
	}
	mgr.closed = true
	servers := mgr.servers
	mgr.servers = nil
	mgr.mu.Unlock()
	mgr.broker.Shutdown()
	var wg sync.WaitGroup
	for _, s := range servers {
		s.stop()
		if s.retry != nil {
			s.retry.Stop()
		}
		wg.Go(func() { closeSession(s.info.Client) })
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
