package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/session"
	"github.com/xiehqing/hiagent-core/internal/skills"
)

func (a *sessionAgent) compactionOptions() *config.Options {
	if a.cfg != nil {
		return a.cfg.Config().Options
	}
	return &config.Options{DisableAutoSummarize: a.disableAutoSummarize}
}

func shouldCompact(window, used int64, options *config.Options) bool {
	if window <= 0 || options.DisableAutoSummarize {
		return false
	}
	if threshold := options.AutoSummarizeThreshold; threshold != nil {
		return used >= (window*int64(*threshold)+99)/100
	}
	if window > largeContextWindowThreshold {
		return window-used <= largeContextWindowBuffer
	}
	return window-used <= window/5
}

func compactionTailBudget(window int64, options *config.Options) int64 {
	if options.Compaction != nil && options.Compaction.TailTokens != nil {
		return *options.Compaction.TailTokens
	}
	return window * 15 / 100
}

// compactionCut finds the oldest safe turn boundary whose suffix fits the
// budget. The prefix must contain more than a previous checkpoint.
func compactionCut(messages []message.Message, budget int64) (cut int, keptTokens int64) {
	cut = len(messages)
	if budget <= 0 || cut < 2 {
		return cut, 0
	}

	// Pending tool pairs can span a user message. Mark boundaries where
	// splitting the transcript would separate a stored call from its result.
	calls := make(map[string]int)
	spans := make([]int, len(messages)+1)
	for i, msg := range messages {
		for _, call := range msg.ToolCalls() {
			calls[call.ID] = i
		}
		for _, result := range msg.ToolResults() {
			if start, ok := calls[result.ToolCallID]; ok && start < i {
				spans[start+1]++
				spans[i+1]--
			}
		}
	}
	for i := 1; i < len(spans); i++ {
		spans[i] += spans[i-1]
	}

	firstCut := 1
	if messages[0].IsSummaryMessage {
		firstCut++
	}
	var tokens int64
	for i := len(messages) - 1; i >= firstCut; i-- {
		tokens += estimateMessageTokens(messages[i])
		if tokens > budget {
			break
		}
		if msg := messages[i]; msg.Role == message.User && !msg.IsSummaryMessage && spans[i] == 0 {
			cut, keptTokens = i, tokens
		}
	}
	return cut, keptTokens
}

func estimateMessageTokens(msg message.Message) int64 {
	// Budget a little overhead per message and count content sent to the
	// model. Attachments are estimated separately from their wire encoding.
	tokens := int64(4)
	for _, part := range msg.Parts {
		switch part := part.(type) {
		case message.TextContent:
			tokens += int64(skills.ApproxTokenCount(part.Text))
		case message.ReasoningContent:
			tokens += int64(skills.ApproxTokenCount(part.Thinking))
		case message.ToolCall:
			tokens += int64(skills.ApproxTokenCount(part.Name) + skills.ApproxTokenCount(part.Input) + 4)
		case message.ToolResult:
			tokens += int64(skills.ApproxTokenCount(part.Content) + 4)
			if part.Data != "" {
				tokens += 1024
			}
		case message.BinaryContent:
			if strings.HasPrefix(part.MIMEType, "text/") {
				tokens += int64((len(part.Data) + 3) / 4)
			} else {
				tokens += 1024
			}
		case message.ImageURLContent:
			tokens += 1024
		}
	}
	return tokens
}

func (a *sessionAgent) getSessionMessages(ctx context.Context, s session.Session) ([]message.Message, error) {
	if s.SummaryMessageID != "" {
		summary, err := a.messages.Get(ctx, s.SummaryMessageID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to load summary: %w", err)
		}
		if err == nil && summary.SessionID == s.ID {
			anchor := summary.ID
			if finish := summary.FinishPart(); finish != nil && finish.CompactionTailID != "" {
				anchor = finish.CompactionTailID
			}
			msgs, err := a.messages.ListFrom(ctx, s.ID, anchor)
			if err != nil {
				return nil, fmt.Errorf("failed to list messages from compaction boundary: %w", err)
			}
			if slices.ContainsFunc(msgs, func(m message.Message) bool { return m.ID == summary.ID }) {
				summary.Role = message.User
				summary.IsSummaryMessage = true
				msgs = slices.DeleteFunc(msgs, func(m message.Message) bool {
					return m.IsSummaryMessage || m.ID == summary.ID
				})
				return slices.Insert(msgs, 0, summary), nil
			}
		}
	}
	msgs, err := a.messages.List(ctx, s.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}
	return slices.DeleteFunc(msgs, func(m message.Message) bool { return m.IsSummaryMessage }), nil
}

// Anthropic signed thinking belongs to the original prompt and tool setup.
// The separate summary request can use the answers without replaying it.
func summaryMessages(messages []fantasy.Message) []fantasy.Message {
	for i := range messages {
		messages[i].Content = slices.DeleteFunc(messages[i].Content, func(part fantasy.MessagePart) bool {
			return part.GetType() == fantasy.ContentTypeReasoning &&
				anthropic.GetReasoningMetadata(part.Options()) != nil
		})
	}
	return slices.DeleteFunc(messages, func(msg fantasy.Message) bool { return len(msg.Content) == 0 })
}

func summaryProviderOptions(options fantasy.ProviderOptions) fantasy.ProviderOptions {
	anthropicOptions, ok := options[anthropic.Name].(*anthropic.ProviderOptions)
	if !ok || anthropicOptions == nil || (anthropicOptions.Thinking == nil && anthropicOptions.Effort == nil) {
		return options
	}
	copied := *anthropicOptions
	copied.Thinking, copied.Effort = nil, nil
	options = maps.Clone(options)
	options[anthropic.Name] = &copied
	return options
}
