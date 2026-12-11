package agent

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/xiehqing/hiagent-core/internal/agent/tools"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/shell"
)

type backgroundJobReportsKey struct{}
type subAgentReporterKey struct{}

// WithBackgroundJobReports allows job completions to resume interactive sessions.
func WithBackgroundJobReports(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundJobReportsKey{}, true)
}

func (a *sessionAgent) backgroundJobContext(ctx context.Context, call SessionAgentCall, s session.Session) context.Context {
	ctx = tools.WithJobSession(ctx, shell.JobScope{
		WorkspaceID: a.jobWorkspaceID,
		SessionID:   cmp.Or(s.ParentSessionID, s.ID),
	})
	if call.jobContext == nil || call.NonInteractive || a.isSubAgent {
		return tools.WithJobReporter(ctx, nil)
	}
	ctx = tools.WithJobReporter(ctx, func(job *shell.BackgroundShell) {
		go a.reportBackgroundJob(call, job)
	})
	return context.WithValue(ctx, subAgentReporterKey{}, func(id, status string) {
		go a.reportCompletion(call, fmt.Sprintf(
			"[HiAgent subagent task] Task %q is %s. Use agent_task with action status to retrieve its result.",
			id, status,
		))
	})
}

func (a *sessionAgent) reportBackgroundJob(call SessionAgentCall, job *shell.BackgroundShell) {
	ctx := call.jobContext
	if !job.WaitContext(ctx) || ctx.Err() != nil || !job.ClaimCompletion() {
		return
	}
	status := "successfully"
	if err := job.ExitError(); err != nil {
		status = "with an error"
		if code := shell.ExitCode(err); code != 0 {
			status = fmt.Sprintf("with exit code %d", code)
		}
	}
	a.reportCompletion(call, fmt.Sprintf(
		"[HiAgent background job] Job %s completed %s. Use job_output with shell_id %q if its output is needed for the task.",
		job.ID, status, job.ID,
	))
}

func (a *sessionAgent) reportCompletion(call SessionAgentCall, prompt string) {
	ctx := call.jobContext
	if ctx.Err() != nil {
		return
	}
	call.Prompt = prompt
	call.Attachments = nil
	if _, err := a.Run(ctx, call); err != nil && ctx.Err() == nil {
		slog.Warn("Could not deliver background task completion", "session_id", call.SessionID, "error", err)
	}
}
