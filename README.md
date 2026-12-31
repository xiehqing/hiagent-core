# HiAgent Core

HiAgent Core is a terminal-first AI coding assistant and application runtime built in Go. It provides:

- A `hiagent` CLI for interactive and non-interactive AI workflows
- A local/server mode API for workspace, session, config, LSP, MCP, and permission management
- A reusable `appsdk` package for embedding the runtime into your own Go services
- Persistent storage backed by SQLite or MySQL

The codebase is based around a workspace-centric model: configuration, providers, sessions, messages, file history, and agent execution all hang off a workspace context.

## Features

- Interactive TUI for coding tasks and project conversations
- Non-interactive `hiagent run` mode for scripting and automation
- Workspace/session lifecycle management
- Provider and model configuration backed by database tables
- MCP and LSP integration
- Permission-gated tool execution
- Built-in HTTP API for local or remote control
- Go SDK for embedding the runtime in other applications

## Project Layout

- [main.go](/C:/zorktech/projects/backen/hiagentgo/main.go): CLI entrypoint
- [internal/cmd](/C:/zorktech/projects/backen/hiagentgo/internal/cmd): Cobra commands such as `run`, `server`, `login`, `session`, `stats`
- [internal/app](/C:/zorktech/projects/backen/hiagentgo/internal/app): core application runtime
- [internal/config](/C:/zorktech/projects/backen/hiagentgo/internal/config): configuration loading, persistence, provider/model resolution
- [internal/db](/C:/zorktech/projects/backen/hiagentgo/internal/db): database connections, migrations, generated query layer
- [internal/server](/C:/zorktech/projects/backen/hiagentgo/internal/server): HTTP server and controller endpoints
- [internal/workspace](/C:/zorktech/projects/backen/hiagentgo/internal/workspace): workspace abstraction for local/app/client usage
- [pkg/appsdk](/C:/zorktech/projects/backen/hiagentgo/pkg/appsdk): embeddable Go SDK

## Requirements

- Go `1.26.3`
- SQLite or MySQL
- A configured model provider in the database/config store

## Build

```bash
go build -o hiagent .
```

On Windows PowerShell:

```powershell
go build -o hiagent.exe .
```

## Run

Start the interactive TUI:

```bash
go run . 
```

Run a single prompt non-interactively:

```bash
go run . run "Explain this repository structure"
```

Use a custom working directory and data directory:

```bash
go run . --cwd /path/to/project --data-dir /path/to/.hiagent
```

Use MySQL instead of SQLite:

```bash
go run . --driver mysql --dsn "user:password@tcp(localhost:3306)/hiagent"
```

## Server Mode

Start the API server:

```bash
go run . server
```

By default the server binds to:

- Unix: `unix:///tmp/hiagent-<uid>.sock`
- Windows: `npipe:////./pipe/hiagent-<uid>.sock`

You can override the host with:

```bash
go run . server --host tcp://127.0.0.1:8080
```

The API exposes endpoints for:

- health and version
- workspace creation and inspection
- session history and messages
- provider listing
- LSP and MCP operations
- permission controls
- config mutation

See [internal/server/server.go](/C:/zorktech/projects/backen/hiagentgo/internal/server/server.go) and the generated swagger artifacts under [internal/swagger](/C:/zorktech/projects/backen/hiagentgo/internal/swagger).

## Configuration and Storage

The runtime supports both SQLite and MySQL through the shared DB layer in [internal/db](/C:/zorktech/projects/backen/hiagentgo/internal/db).

Important persisted data includes:

- sessions
- messages
- file history
- provider catalog
- model catalog
- config records

Recent changes in this repository also move more config behavior toward DB-backed storage under `internal/config`.

## Common Commands

Interactive mode:

```bash
hiagent
```

Non-interactive prompt:

```bash
hiagent run "Summarize the latest changes"
```

Continue a session:

```bash
hiagent --session <session-id>
hiagent run --session <session-id> "Follow up on the previous answer"
```

Start the server:

```bash
hiagent server
```

Generate the config JSON schema:

```bash
hiagent schema
```

## Remote MCP and background execution

### MCP connections and timeouts

Each App owns its MCP connections, tools, prompts, resources, and notifications. Workspaces can reuse a server name independently. For a request-response HTTP server, pass an option like this to `appsdk.New`.

```go
seconds := 120
option := appsdk.WithMCPServer("catalog", appsdk.MCPConfig{
    Type:                 appsdk.MCPTypeHTTP,
    URL:                  "https://example.com/mcp",
    Timeout:              45,
    ToolTimeout:          &seconds,
    DisableStandaloneSSE: true,
})
```

- `disable_standalone_sse` defaults to `false`. Set it to `true` to skip the separate server notification GET for Streamable HTTP. SSE responses to POST requests still work. Keep the default for live server notifications. Legacy `sse` and `stdio` ignore this setting. One-shot HTTP inspection methods always skip the standalone GET.
- `timeout` applies separately to connection setup and each list request. It defaults to 45 seconds, or 120 seconds with OAuth. A ping waits at most 10 seconds.
- `tool_timeout` bounds each tool call, resource read, and prompt retrieval in seconds. The default is 600. Set an explicit nonpositive value to disable this limit. A shorter caller deadline takes precedence.
- A timed-out list keeps its last good snapshot. The client retries stale lists with backoff or after a successful call. It never replays the tool call to refresh a list.

### Remote sign-in and background execution

Set `"oauth": {}` on an individual HTTP or SSE MCP server in `hiagent.json` to enable browser sign-in with dynamic client registration. For a pre-registered client, configure `oauth.client_id`, an optional `oauth.client_secret`, and `oauth.callback_port` if the provider requires a fixed callback at `http://127.0.0.1:<port>/callback`. OAuth tokens are held in memory for the connection. MCP text output above 32 KiB becomes a preview and a path under `mcp-output`. The same safeguard applies at 256 KiB to other tool text, with full output saved under `tool-output` in the data directory.

Use `job_list`, `job_output`, and `job_kill` to manage background Shell jobs in the current session. Run `agent` with `background: true` to get a task ID for `agent_task`. The control tool supports `status`, `message`, `model`, and `cancel`. Model changes apply at the next step and use the subagent's configured provider. Interactive sessions receive completion notices for background jobs and subagents.

Configure lifecycle commands in `hooks` for tool success or failure, top-level session creation and deletion, turns, permissions, and context compaction. Only `PreToolUse` can affect a tool call. [Hook event names and payloads](internal/skills/builtin/hiagent-hooks/SKILL.md).

## Long-session compaction

Compaction summarizes earlier messages and preserves complete recent turns verbatim. The default tail budget is roughly 15% of the model's context window. Under `options` in `hiagent.json`, set `auto_summarize_threshold` to a context usage percentage from 1 to 99, or omit it to use the existing automatic thresholds. Set `compaction.tail_tokens` to override the tail budget. A value of zero summarizes the entire active context.

## Using the Go SDK

The SDK lives in [pkg/appsdk](/C:/zorktech/projects/backen/hiagentgo/pkg/appsdk).

Minimal example:

```go
package main

import (
	"context"
	"database/sql"
	"log"

	_ "modernc.org/sqlite"
	"github.com/xiehqing/hiagent-core/pkg/appsdk"
)

func main() {
	conn, err := sql.Open("sqlite", `C:\project\.hiagent\hi_agent.db`)
	if err != nil {
		log.Fatal(err)
	}
	if err := appsdk.AutoMigrations(conn); err != nil {
		log.Fatal(err)
	}
	app, err := appsdk.New(context.Background(), conn,
		appsdk.WithWorkDir(`C:\project`),
		appsdk.WithDataDir(`C:\project\.hiagent`),
		appsdk.WithSkipPermissionRequests(true),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer app.Shutdown()

	_, err = app.SubmitMessage(context.Background(), "Help me review this project", "", false)
	if err != nil {
		log.Fatal(err)
	}
}
```

Useful SDK options include:

- `WithWorkDir(...)`
- `WithDataDir(...)`
- `WithSkipPermissionRequests(...)`
- `WithSelectedProvider(...)`
- `WithSelectedModel(...)`
- `WithAdditionalSystemPrompt(...)`
- `WithTools(...)`

Pass an initialized database connection with your provider/model configuration.
`App.Shutdown()` closes that connection.

Custom tools implement `charm.land/fantasy.AgentTool`. For typed inputs and
automatic JSON Schema generation, use `fantasy.NewAgentTool`:

```go
greet := fantasy.NewAgentTool("greet", "Greet a person by name",
	func(ctx context.Context, input struct {
		Name string `json:"name" description:"Person to greet"`
	}, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("Hello, " + input.Name), nil
	},
)

app, err := appsdk.New(ctx, conn,
	appsdk.WithWorkDir(workDir),
	appsdk.WithTools(greet),
)
```

Import `charm.land/fantasy` for this example. Repeated `WithTools` calls append
tools. Tools remain available after model/tool refreshes and agent
reinitialization, and are exposed only to the main agent. They are runtime
dependencies and are not serialized into config. `options.disabled_tools` also
applies to custom names. Nil tools, empty names, duplicate custom names, and
conflicts with enabled built-in/MCP tools return errors. Custom tools use the
existing PreToolUse hooks; handlers remain responsible for authorization,
cancellation, and synchronization of shared business state. Provider cache
options are isolated from the caller's tool object. Custom tool names and
schemas should remain stable after initialization. Resources used by handlers
remain owned by the caller.

## OpenAI protocol selection

Providers of type `openai` or `openai-compat` accept `api_format`:

| Value | Behavior |
|---|---|
| `auto` (default) | GPT-6 and later generations use Responses; other models retain their existing routing |
| `chat-completions` | Use `/chat/completions` for Chat-only gateways |
| `responses` | Use `/responses`, including gateway-specific model aliases |

Configuration lives in the global/workspace JSON records in `data_config`.
For an existing provider, add this fragment; workspace settings take precedence:

```json
{"providers":{"my-relay":{"api_format":"responses"}}}
```

The SDK also supports an instance-local override that survives config reloads
without being persisted:

```go
app, err := appsdk.New(ctx, conn,
	appsdk.WithWorkDir(workDir),
	appsdk.WithProviderAPIFormat("my-relay", appsdk.APIFormatResponses),
)
```

Use `appsdk.APIFormatChatCompletions` for a Chat-only gateway. GPT-6 requests use
`max_completion_tokens` for Chat and `max_output_tokens` for Responses, with
reasoning parameters adapted as well. Existing `max_tokens` behavior for older
third-party models is preserved.

Official GPT-6.1 Sol tool calls require Responses. Forcing Chat requires the
gateway to translate tool calls itself. Failed requests are not retried using a
different protocol automatically.

## Development

Run focused tests:

```bash
go test ./internal/config
go test ./pkg/appsdk -run '^$'
```

Run the full suite:

```bash
go test ./...
```

Note: some tests in this repository are environment-dependent and may expect external services such as MySQL to be available.

## Notes

- Provider availability at runtime depends on both the provider catalog and effective configuration.
- If a provider exists in the database but is missing required runtime settings such as `api_key` or endpoint, it may be skipped during provider configuration.
- In server/client mode, model overrides and config writes flow through the workspace APIs rather than directly mutating local state.

## License

Please refer to the repository license file if present in your distribution or upstream source.
