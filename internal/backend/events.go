package backend

import (
	"context"

	tea "charm.land/bubbletea/v2"

	mcptools "github.com/xiehqing/hiagent-core/internal/agent/tools/mcp"
	"github.com/xiehqing/hiagent-core/internal/app"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
)

// SubscribeEvents returns a workspace event channel and a signal for a gap in that channel.
func (b *Backend) SubscribeEvents(ctx context.Context, workspaceID string) (<-chan pubsub.Event[tea.Msg], <-chan struct{}, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, nil, err
	}

	events, overflow := ws.EventsWithOverflow(ctx)
	return events, overflow, nil
}

// GetLSPStates returns the state of all LSP clients.
func (b *Backend) GetLSPStates(workspaceID string) (map[string]app.LSPClientInfo, error) {
	_, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return app.GetLSPStates(), nil
}

// GetLSPDiagnostics returns diagnostics for a specific LSP client in
// the workspace.
func (b *Backend) GetLSPDiagnostics(workspaceID, lspName string) (any, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	for name, client := range ws.LSPManager.Clients().Seq2() {
		if name == lspName {
			return client.GetDiagnostics(), nil
		}
	}

	return nil, ErrLSPClientNotFound
}

// GetWorkspaceConfig returns the workspace-level configuration.
func (b *Backend) GetWorkspaceConfig(workspaceID string) (*config.Config, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Cfg.Config(), nil
}

// GetWorkspaceProviders returns the configured providers for a
// workspace.
func (b *Backend) GetWorkspaceProviders(workspaceID string) (any, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	providers, err := config.KnownProviders(ws.Cfg.Conn())
	if err != nil {
		return nil, err
	}
	return providers, nil
}

// LSPStart starts an LSP server for the given path.
func (b *Backend) LSPStart(ctx context.Context, workspaceID, path string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	ws.LSPManager.Start(ctx, path)
	return nil
}

// LSPStopAll stops all LSP servers for a workspace.
func (b *Backend) LSPStopAll(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	ws.LSPManager.StopAll(ctx)
	return nil
}

// MCPGetStates returns the current state of all MCP clients.
func (b *Backend) MCPGetStates(id string) (map[string]mcptools.ClientInfo, error) {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return nil, err
	}
	return ws.MCP.GetStates(), nil
}

func (b *Backend) MCPRefreshPrompts(ctx context.Context, id, name string) error {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return err
	}
	return ws.MCP.RefreshPrompts(ctx, name)
}

func (b *Backend) MCPRefreshResources(ctx context.Context, id, name string) error {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return err
	}
	return ws.MCP.RefreshResources(ctx, name)
}
