package model

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xiehqing/hiagent-core/internal/agent"
	agenttools "github.com/xiehqing/hiagent-core/internal/agent/tools"
	"github.com/xiehqing/hiagent-core/internal/diff"
	"github.com/xiehqing/hiagent-core/internal/fsext"
	"github.com/xiehqing/hiagent-core/internal/history"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/ui/common"
	"github.com/xiehqing/hiagent-core/internal/ui/styles"
	"github.com/xiehqing/hiagent-core/internal/ui/util"
	"github.com/xiehqing/hiagent-core/internal/workspace"
)

// loadSessionMsg is a message indicating that a session and its files have
// been loaded.
type loadSessionMsg struct {
	session   *session.Session
	files     []SessionFile
	readFiles []string
}

type sessionMessages struct {
	messages []message.Message
	nested   map[string][]message.Message
}

func loadSessionMessages(ctx context.Context, ws workspace.Workspace, sessionID string) (sessionMessages, error) {
	messages, err := ws.ListMessages(ctx, sessionID)
	if err != nil {
		return sessionMessages{}, err
	}
	nested := make(map[string][]message.Message)
	var loadNested func([]message.Message)
	loadNested = func(messages []message.Message) {
		for _, msg := range messages {
			for _, call := range msg.ToolCalls() {
				if call.Name != agent.AgentToolName && call.Name != agenttools.AgenticFetchToolName {
					continue
				}
				id := ws.CreateAgentToolSessionID(msg.ID, call.ID)
				if _, seen := nested[id]; seen {
					continue
				}
				children, _ := ws.ListMessages(ctx, id)
				nested[id] = children
				loadNested(children)
			}
		}
	}
	loadNested(messages)
	return sessionMessages{messages: messages, nested: nested}, ctx.Err()
}

// sessionResync tracks live events received while reading a replacement snapshot.
type sessionResync struct {
	id             string
	sessionUpdated bool
	events         map[string][]pubsub.Event[message.Message]
}

type sessionResyncedMsg struct {
	request  *sessionResync
	session  *session.Session
	messages sessionMessages
	err      error
}

func (m *UI) reloadSessionMessages(refreshSession bool) tea.Cmd {
	request := &sessionResync{
		id:     m.session.ID,
		events: make(map[string][]pubsub.Event[message.Message]),
	}
	m.sessionResync = request
	ws := m.com.Workspace
	return func() tea.Msg {
		ctx := context.Background()
		result := sessionResyncedMsg{request: request}
		if refreshSession {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
			defer cancel()

			sess, err := ws.GetSession(ctx, request.id)
			if err != nil {
				result.err = err
				return result
			}
			result.session = &sess
		}
		result.messages, result.err = loadSessionMessages(ctx, ws, request.id)
		return result
	}
}

// mergeSessionEvents preserves snapshot ordering and applies concurrent changes by ID.
func mergeSessionEvents(snapshot []message.Message, events []pubsub.Event[message.Message]) []message.Message {
	positions := make(map[string]int, len(snapshot))
	for i, msg := range snapshot {
		positions[msg.ID] = i
	}
	for _, event := range events {
		msg := event.Payload
		i, exists := positions[msg.ID]
		if exists && snapshot[i].UpdatedAt > msg.UpdatedAt {
			continue
		}
		switch event.Type {
		case pubsub.DeletedEvent:
			if exists {
				snapshot[i] = message.Message{}
				delete(positions, msg.ID)
			}
		case pubsub.CreatedEvent, pubsub.UpdatedEvent:
			if exists {
				snapshot[i] = msg
			} else {
				positions[msg.ID] = len(snapshot)
				snapshot = append(snapshot, msg)
			}
		}
	}
	return slices.DeleteFunc(snapshot, func(msg message.Message) bool { return msg.ID == "" })
}

// lspFilePaths returns deduplicated file paths from both modified and read
// files for starting LSP servers.
func (msg loadSessionMsg) lspFilePaths() []string {
	seen := make(map[string]struct{}, len(msg.files)+len(msg.readFiles))
	paths := make([]string, 0, len(msg.files)+len(msg.readFiles))
	for _, f := range msg.files {
		p := f.LatestVersion.Path
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	for _, p := range msg.readFiles {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	return paths
}

// SessionFile tracks the first and latest versions of a file in a session,
// along with the total additions and deletions.
type SessionFile struct {
	FirstVersion  history.File
	LatestVersion history.File
	Additions     int
	Deletions     int
}

// loadSession loads the session along with its associated files and computes
// the diff statistics (additions and deletions) for each file in the session.
// It returns a tea.Cmd that, when executed, fetches the session data and
// returns a sessionFilesLoadedMsg containing the processed session files.
func (m *UI) loadSession(sessionID string) tea.Cmd {
	return func() tea.Msg {
		session, err := m.com.Workspace.GetSession(context.Background(), sessionID)
		if err != nil {
			return util.ReportError(err)
		}

		sessionFiles, err := m.loadSessionFiles(sessionID)
		if err != nil {
			return util.ReportError(err)
		}

		readFiles, err := m.com.Workspace.FileTrackerListReadFiles(context.Background(), sessionID)
		if err != nil {
			slog.Error("Failed to load read files for session", "error", err)
		}

		return loadSessionMsg{
			session:   &session,
			files:     sessionFiles,
			readFiles: readFiles,
		}
	}
}

func (m *UI) loadSessionFiles(sessionID string) ([]SessionFile, error) {
	files, err := m.com.Workspace.ListSessionHistory(context.Background(), sessionID)
	if err != nil {
		return nil, err
	}

	filesByPath := make(map[string][]history.File)
	for _, f := range files {
		filesByPath[f.Path] = append(filesByPath[f.Path], f)
	}
	sessionFiles := make([]SessionFile, 0, len(filesByPath))
	for _, versions := range filesByPath {
		if len(versions) == 0 {
			continue
		}

		first := versions[0]
		last := versions[0]
		for _, v := range versions {
			if v.Version < first.Version {
				first = v
			}
			if v.Version > last.Version {
				last = v
			}
		}

		_, additions, deletions := diff.GenerateDiff(first.Content, last.Content, first.Path)

		sessionFiles = append(sessionFiles, SessionFile{
			FirstVersion:  first,
			LatestVersion: last,
			Additions:     additions,
			Deletions:     deletions,
		})
	}

	slices.SortFunc(sessionFiles, func(a, b SessionFile) int {
		if a.LatestVersion.UpdatedAt > b.LatestVersion.UpdatedAt {
			return -1
		}
		if a.LatestVersion.UpdatedAt < b.LatestVersion.UpdatedAt {
			return 1
		}
		return 0
	})
	return sessionFiles, nil
}

// handleFileEvent processes file change events and updates the session file
// list with new or updated file information.
func (m *UI) handleFileEvent(file history.File) tea.Cmd {
	if m.session == nil || file.SessionID != m.session.ID {
		return nil
	}

	return func() tea.Msg {
		sessionFiles, err := m.loadSessionFiles(m.session.ID)
		// could not load session files
		if err != nil {
			return util.NewErrorMsg(err)
		}

		return sessionFilesUpdatesMsg{
			sessionFiles: sessionFiles,
		}
	}
}

// filesInfo renders the modified files section for the sidebar, showing files
// with their addition/deletion counts.
func (m *UI) filesInfo(cwd string, width, maxItems int, isSection bool) string {
	t := m.com.Styles

	title := t.Files.SectionTitle.Render("Modified Files")
	if isSection {
		title = common.Section(t, "Modified Files", width)
	}
	list := t.Files.EmptyMessage.Render("None")
	var filesWithChanges []SessionFile
	for _, f := range m.sessionFiles {
		if f.Additions == 0 && f.Deletions == 0 {
			continue
		}
		filesWithChanges = append(filesWithChanges, f)
	}
	if len(filesWithChanges) > 0 {
		list = fileList(t, cwd, filesWithChanges, width, maxItems)
	}

	return lipgloss.NewStyle().Width(width).Render(fmt.Sprintf("%s\n\n%s", title, list))
}

// fileList renders a list of files with their diff statistics, truncating to
// maxItems and showing a "...and N more" message if needed.
func fileList(t *styles.Styles, cwd string, filesWithChanges []SessionFile, width, maxItems int) string {
	if maxItems <= 0 {
		return ""
	}
	var renderedFiles []string
	filesShown := 0

	for _, f := range filesWithChanges {
		// Skip files with no changes
		if filesShown >= maxItems {
			break
		}

		// Build stats string with colors
		var statusParts []string
		if f.Additions > 0 {
			statusParts = append(statusParts, t.Files.Additions.Render(fmt.Sprintf("+%d", f.Additions)))
		}
		if f.Deletions > 0 {
			statusParts = append(statusParts, t.Files.Deletions.Render(fmt.Sprintf("-%d", f.Deletions)))
		}
		extraContent := strings.Join(statusParts, " ")

		// Format file path
		filePath := f.FirstVersion.Path
		if rel, err := filepath.Rel(cwd, filePath); err == nil {
			filePath = rel
		}
		filePath = fsext.DirTrim(filePath, 2)
		filePath = ansi.Truncate(filePath, width-(lipgloss.Width(extraContent)-2), "…")

		line := t.Files.Path.Render(filePath)
		if extraContent != "" {
			line = fmt.Sprintf("%s %s", line, extraContent)
		}

		renderedFiles = append(renderedFiles, line)
		filesShown++
	}

	if len(filesWithChanges) > maxItems {
		remaining := len(filesWithChanges) - maxItems
		renderedFiles = append(renderedFiles, t.Files.TruncationHint.Render(fmt.Sprintf("…and %d more", remaining)))
	}

	return lipgloss.JoinVertical(lipgloss.Left, renderedFiles...)
}

// startLSPs starts LSP servers for the given file paths.
func (m *UI) startLSPs(paths []string) tea.Cmd {
	if len(paths) == 0 {
		return nil
	}

	return func() tea.Msg {
		ctx := context.Background()
		for _, path := range paths {
			m.com.Workspace.LSPStart(ctx, path)
		}
		return nil
	}
}
