package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/catwalk/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/agent/tools"
	"github.com/xiehqing/hiagent-core/internal/db"
	"github.com/xiehqing/hiagent-core/internal/session"
)

type controlledTestAgent struct {
	SessionAgent
	model Model
	run   func(context.Context, SessionAgentCall) (*fantasy.AgentResult, error)
}

func (a controlledTestAgent) Model() Model { return a.model }

func (a controlledTestAgent) Run(ctx context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
	return a.run(ctx, call)
}

func TestBackgroundSubAgentControlsAreSessionScoped(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Connect(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	c := newCustomToolCoordinator()
	provider, ok := c.cfg.Config().Providers.Get("test")
	require.True(t, ok)
	provider.Models = append(provider.Models, catwalk.Model{ID: "alternate", Name: "Alternate"})
	c.cfg.Config().Providers.Set("test", provider)
	c.sessions = session.NewService(db.New(conn), conn)
	c.tasks = make(map[string]*subAgentTask)
	c.jobContext, c.cancelJobs = context.WithCancel(ctx)
	t.Cleanup(func() {
		c.cancelJobs()
		c.tasksWG.Wait()
	})
	parent, err := c.sessions.Create(ctx, "Parent")
	require.NoError(t, err)
	other, err := c.sessions.Create(ctx, "Other")
	require.NoError(t, err)

	release := make(chan struct{})
	applied := make(chan struct {
		model string
		input []string
	}, 1)
	agent := controlledTestAgent{
		model: Model{ModelCfg: c.cfg.Config().Models["large"]},
		run: func(ctx context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			model, messages := call.task.prepareStep()
			var modelID string
			if model != nil {
				modelID = model.ModelCfg.Model
			}
			applied <- struct {
				model string
				input []string
			}{modelID, messages}
			return &fantasy.AgentResult{}, nil
		},
	}
	_, err = c.startSubAgent(ctx, subAgentParams{
		Agent: agent, SessionID: parent.ID, AgentMessageID: "message", ToolCallID: "call", Prompt: "Start",
	})
	require.NoError(t, err)
	id := c.sessions.CreateAgentToolSessionID("message", "call")
	runControl := func(sessionID string, params subAgentControlParams) fantasy.ToolResponse {
		params.TaskID = id
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		response, err := c.subAgentControlTool().Run(context.WithValue(ctx, tools.SessionIDContextKey, sessionID),
			fantasy.ToolCall{Name: subAgentControlToolName, Input: string(payload)})
		require.NoError(t, err)
		return response
	}
	require.True(t, runControl(other.ID, subAgentControlParams{Action: "cancel"}).IsError)
	require.False(t, runControl(parent.ID, subAgentControlParams{Action: "message", Message: "Follow up"}).IsError)
	require.False(t, runControl(parent.ID, subAgentControlParams{Action: "model", Model: "alternate"}).IsError)
	close(release)
	select {
	case settings := <-applied:
		require.Equal(t, "alternate", settings.model)
		require.Equal(t, []string{"Follow up"}, settings.input)
	case <-time.After(5 * time.Second):
		t.Fatal("subagent did not receive its controls")
	}
	c.tasksWG.Wait()
	require.Contains(t, runControl(parent.ID, subAgentControlParams{Action: "status"}).Content, "completed")
}
