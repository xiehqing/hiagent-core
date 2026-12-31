package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/xiehqing/hiagent-core/internal/config"
)

type listKind uint8

const (
	toolList listKind = iota
	promptList
	resourceList
	listCount
)

type catalog struct {
	tools     []*Tool
	prompts   []*Prompt
	resources []*Resource
	stale     map[listKind]bool
}

func (c *catalog) load(ctx context.Context, session *ClientSession, cfg config.MCPConfig, kind listKind) (err error) {
	switch kind {
	case toolList:
		c.tools, err = getTools(ctx, session)
		c.tools = filterDisabledTools(cfg, c.tools)
	case promptList:
		c.prompts, err = getPrompts(ctx, session)
	case resourceList:
		c.resources, err = getResources(ctx, session)
	}
	return err
}

func discover(ctx context.Context, session *ClientSession, cfg config.MCPConfig) (catalog, error) {
	c := catalog{stale: make(map[listKind]bool)}
	for kind := range listCount {
		err := c.load(ctx, session, cfg, kind)
		if ctx.Err() != nil {
			return catalog{}, ctx.Err()
		}
		if err == nil {
			continue
		}
		if errors.Is(err, context.DeadlineExceeded) {
			c.stale[kind] = true
		} else if kind != resourceList {
			return catalog{}, err
		}
		slog.Warn("MCP list unavailable during discovery", "error", err)
	}
	return c, nil
}

func (mgr *Manager) publishCatalogLocked(s *server) {
	s.info.Counts = Counts{Tools: len(s.tools), Prompts: len(s.info.Prompts), Resources: len(s.info.Resources)}
	mgr.publishLocked(s)
	// If even the first tools/list timed out, there may be no tool to call
	// to trigger recovery. Keep a single bounded-backoff retry per server.
	if len(s.stale) == 0 {
		if s.retry != nil {
			s.retry.Stop()
			s.retry = nil
		}
		s.backoff = 0
	} else if s.retry == nil {
		s.backoff = min(max(s.backoff*2, time.Second), time.Minute)
		session := s.info.Client
		s.retry = time.AfterFunc(s.backoff, func() { mgr.retryStale(s.name, session) })
	}
}

// A successful call also wakes pending refreshes. Only list requests are
// replayed, never the original tool invocation.
func (mgr *Manager) retryStale(name string, session *ClientSession) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	s := mgr.servers[name]
	if s == nil || s.info.Client != session || s.retry == nil {
		return
	}
	s.retry.Stop()
	s.retry = nil
	for kind := range s.stale {
		delete(s.stale, kind)
		go func() {
			if err := mgr.refresh(s.life, name, session, kind); err != nil && s.life.Err() == nil {
				slog.Debug("MCP list retry failed", "name", name, "error", err)
			}
		}()
	}
}

// refresh leaves the last good snapshot intact on failure. Results from
// a retired connection cannot overwrite a replacement connection's lists.
func (mgr *Manager) refresh(ctx context.Context, name string, session *ClientSession, kind listKind) error {
	s, current := mgr.current(name)
	if session == nil || current != session {
		return fmt.Errorf("mcp %q not available", name)
	}
	if err := s.refresh[kind].Acquire(ctx, 1); err != nil {
		return err
	}
	defer s.refresh[kind].Release(1)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, current = mgr.current(name); current != session {
		return context.Canceled
	}
	var c catalog
	err := c.load(ctx, session, s.config, kind)
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	if mgr.servers[name] != s || s.info.Client != session {
		return context.Canceled
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.stale[kind] = true
			mgr.publishCatalogLocked(s)
		}
		return err
	}
	delete(s.stale, kind)
	switch kind {
	case toolList:
		s.tools = c.tools
	case promptList:
		s.info.Prompts = c.prompts
	case resourceList:
		s.info.Resources = c.resources
	}
	mgr.publishCatalogLocked(s)
	return nil
}

func (mgr *Manager) RefreshTools(ctx context.Context, name string) error {
	_, session := mgr.current(name)
	return mgr.refresh(ctx, name, session, toolList)
}

func (mgr *Manager) RefreshPrompts(ctx context.Context, name string) error {
	_, session := mgr.current(name)
	return mgr.refresh(ctx, name, session, promptList)
}

func (mgr *Manager) RefreshResources(ctx context.Context, name string) error {
	_, session := mgr.current(name)
	return mgr.refresh(ctx, name, session, resourceList)
}

func (mgr *Manager) ListResources(ctx context.Context, name string) ([]*Resource, error) {
	session, err := mgr.getOrRenewClient(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := mgr.refresh(ctx, name, session, resourceList); err != nil {
		return nil, err
	}
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	s := mgr.servers[name]
	if s == nil || s.info.Client != session {
		return nil, context.Canceled
	}
	return s.info.Resources, nil
}
