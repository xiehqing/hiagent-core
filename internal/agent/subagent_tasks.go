package agent

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/openrouter"

	"github.com/xiehqing/hiagent-core/internal/agent/tools"
	"github.com/xiehqing/hiagent-core/internal/config"
)

const (
	subAgentControlToolName = "agent_task"
	maxSubAgentTasks        = 64
	maxTaskMessages         = 16
)

type subAgentTask struct {
	parentID string
	provider string
	cancel   context.CancelFunc

	mu        sync.Mutex
	accepting bool
	inbox     []string
	model     *taskModel
	finished  time.Time
	status    string
	output    string
}

func (t *subAgentTask) prepareStep() (*taskModel, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	inbox := t.inbox
	t.inbox = nil
	return t.model, inbox
}

func (t *subAgentTask) nextTurn() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.inbox) == 0 {
		t.accepting = false
		return ""
	}
	prompt := strings.Join(t.inbox, "\n\n")
	t.inbox = nil
	return prompt
}

func (c *coordinator) startSubAgent(ctx context.Context, params subAgentParams) (fantasy.ToolResponse, error) {
	c.tasksMu.Lock()
	defer c.tasksMu.Unlock()
	if err := c.jobContext.Err(); err != nil {
		return fantasy.ToolResponse{}, err
	}
	if len(c.tasks) >= maxSubAgentTasks {
		var oldestID string
		var oldest time.Time
		for id, task := range c.tasks {
			task.mu.Lock()
			finished := task.finished
			task.mu.Unlock()
			if !finished.IsZero() && (oldest.IsZero() || finished.Before(oldest)) {
				oldestID, oldest = id, finished
			}
		}
		if oldestID == "" {
			return fantasy.NewTextErrorResponse("Too many subagents are running."), nil
		}
		delete(c.tasks, oldestID)
	}

	child, err := c.createSubAgentSession(ctx, params)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	taskCtx, cancel := context.WithCancel(c.jobContext)
	task := &subAgentTask{
		parentID:  params.SessionID,
		provider:  params.Agent.Model().ModelCfg.Provider,
		cancel:    cancel,
		accepting: true,
		status:    "running",
	}
	c.tasks[child.ID] = task
	report, _ := ctx.Value(subAgentReporterKey{}).(func(string, string))
	c.tasksWG.Go(func() {
		defer cancel()
		result, err := c.runSubAgentSession(taskCtx, params, child.ID, task)
		task.mu.Lock()
		task.accepting = false
		task.status = "completed"
		task.output = result.Content
		switch {
		case taskCtx.Err() != nil:
			task.status = "canceled"
		case err != nil:
			task.status = "failed"
			task.output = err.Error()
		case result.IsError:
			task.status = "failed"
		}
		task.finished = time.Now()
		status := task.status
		task.mu.Unlock()
		if report != nil && status != "canceled" {
			report(child.ID, status)
		}
	})
	return fantasy.NewTextResponse(fmt.Sprintf("Subagent started. Task ID %q. Use agent_task to check status, send a message, switch its model, or cancel it.", child.ID)), nil
}

type subAgentControlParams struct {
	TaskID  string `json:"task_id" description:"The task ID returned by agent"`
	Action  string `json:"action" enum:"status,message,model,cancel" description:"Action to perform on the task"`
	Message string `json:"message,omitempty" description:"Message for the subagent on its next model step"`
	Model   string `json:"model,omitempty" description:"Catalog model ID in the subagent's current provider"`
}

func (c *coordinator) subAgentControlTool() fantasy.AgentTool {
	return fantasy.NewAgentTool(subAgentControlToolName, "Check, message, switch the model of, or cancel a background subagent.",
		func(ctx context.Context, params subAgentControlParams, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			c.tasksMu.Lock()
			task := c.tasks[params.TaskID]
			c.tasksMu.Unlock()
			if task == nil || task.parentID != tools.GetSessionFromContext(ctx) {
				return fantasy.NewTextErrorResponse("Subagent task not found in this session."), nil
			}

			var model *taskModel
			if params.Action == "model" {
				var err error
				model, err = c.buildTaskModel(ctx, task.provider, params.Model)
				if err != nil {
					return fantasy.NewTextErrorResponse(err.Error()), nil
				}
			}

			task.mu.Lock()
			defer task.mu.Unlock()
			if params.Action == "status" {
				status := fmt.Sprintf("Subagent %s.", task.status)
				if task.output != "" {
					status += "\n\n" + task.output
				}
				return fantasy.NewTextResponse(status), nil
			}
			if task.status != "running" {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Subagent is %s.", task.status)), nil
			}
			switch params.Action {
			case "cancel":
				task.accepting = false
				task.status = "canceling"
				task.cancel()
				return fantasy.NewTextResponse("Subagent cancellation requested."), nil
			case "message":
				if !task.accepting || len(task.inbox) >= maxTaskMessages {
					return fantasy.NewTextErrorResponse("Subagent cannot accept another message."), nil
				}
				if strings.TrimSpace(params.Message) == "" {
					return fantasy.NewTextErrorResponse("message is required."), nil
				}
				task.inbox = append(task.inbox, params.Message)
				return fantasy.NewTextResponse("Message queued for the subagent."), nil
			case "model":
				if !task.accepting {
					return fantasy.NewTextErrorResponse("Subagent is finishing."), nil
				}
				task.model = model
				return fantasy.NewTextResponse(fmt.Sprintf("Subagent will use %s on its next model step.", params.Model)), nil
			default:
				return fantasy.NewTextErrorResponse("Unknown action."), nil
			}
		})
}

type taskModel struct {
	Model
	providerConfig config.ProviderConfig
}

func (c *coordinator) buildTaskModel(ctx context.Context, providerID, modelID string) (*taskModel, error) {
	cfg, ok := c.cfg.Config().Providers.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("subagent model provider %q not found", providerID)
	}
	catalog := c.cfg.Config().GetModel(providerID, modelID)
	if catalog == nil {
		return nil, fmt.Errorf("model %q not found in provider %q", modelID, providerID)
	}
	selected := config.SelectedModel{Provider: providerID, Model: modelID}
	provider, err := c.buildProvider(cfg, selected, true)
	if err != nil {
		return nil, err
	}
	id := modelID
	if providerID == openrouter.Name && isExactoSupported(modelID) {
		id += ":exacto"
	}
	model, err := provider.LanguageModel(ctx, id)
	if err != nil {
		return nil, err
	}
	return &taskModel{Model: Model{Model: model, CatwalkCfg: *catalog, ModelCfg: selected}, providerConfig: cfg}, nil
}

type taskStepModel struct {
	fantasy.LanguageModel
	config *taskModel
}

// Stream applies the selected model's options to this step without changing
// the default options for other sessions or for context compaction.
func (m taskStepModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	call.ProviderOptions, call.Temperature, call.TopP, call.TopK, call.FrequencyPenalty, call.PresencePenalty =
		mergeCallOptions(m.config.Model, m.config.providerConfig)
	call.MaxOutputTokens = nil
	if n := cmp.Or(m.config.ModelCfg.MaxTokens, m.config.CatwalkCfg.DefaultMaxTokens); n > 0 {
		call.MaxOutputTokens = &n
	}
	return m.LanguageModel.Stream(ctx, call)
}
