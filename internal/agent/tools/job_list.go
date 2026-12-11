package tools

import (
	"context"
	"fmt"
	"strings"

	"charm.land/fantasy"

	"github.com/xiehqing/hiagent-core/internal/shell"
)

const JobListToolName = "job_list"

type jobSessionKey struct{}
type jobReporterKey struct{}

func WithJobSession(ctx context.Context, scope shell.JobScope) context.Context {
	return context.WithValue(ctx, jobSessionKey{}, scope)
}

func WithJobReporter(ctx context.Context, reporter func(*shell.BackgroundShell)) context.Context {
	return context.WithValue(ctx, jobReporterKey{}, reporter)
}

func jobSession(ctx context.Context) shell.JobScope {
	return getContextValue(ctx, jobSessionKey{}, shell.JobScope{SessionID: GetSessionFromContext(ctx)})
}

func reportBackgroundJob(ctx context.Context, job *shell.BackgroundShell) {
	if reporter, ok := ctx.Value(jobReporterKey{}).(func(*shell.BackgroundShell)); ok && reporter != nil {
		reporter(job)
	}
}

func NewJobListTool() fantasy.AgentTool {
	return fantasy.NewAgentTool(JobListToolName, "List background shell jobs for this session.",
		func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			jobs := shell.GetBackgroundShellManager().ListForSession(jobSession(ctx))
			if len(jobs) == 0 {
				return fantasy.NewTextResponse("No background jobs in this session."), nil
			}
			var output strings.Builder
			for _, job := range jobs {
				status := "running"
				if job.IsDone() {
					status = "completed"
				}
				fmt.Fprintf(&output, "%s (%s) %s\n", job.ID, status, job.Description)
			}
			return fantasy.NewTextResponse(output.String()), nil
		})
}
