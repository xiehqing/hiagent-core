package db

import "context"

// AddSessionCost records an independently completed child session.
func (q *Queries) AddSessionCost(ctx context.Context, sessionID string, cost float64) error {
	_, err := q.exec(ctx, nil, "UPDATE sessions SET cost = cost + ? WHERE id = ?", cost, sessionID)
	return err
}

// RecordSessionUsage updates the context size and increments cumulative cost.
func (q *Queries) RecordSessionUsage(ctx context.Context, sessionID string, promptTokens, completionTokens int64, cost float64, summaryID string) error {
	_, err := q.exec(ctx, nil, `UPDATE sessions
SET prompt_tokens = ?, completion_tokens = ?, cost = cost + ?,
    summary_message_id = COALESCE(NULLIF(?, ''), summary_message_id)
WHERE id = ?`, promptTokens, completionTokens, cost, summaryID, sessionID)
	return err
}

func (q *Queries) SetSessionTodos(ctx context.Context, sessionID, todos string) error {
	_, err := q.exec(ctx, nil, "UPDATE sessions SET todos = NULLIF(?, '') WHERE id = ?", todos, sessionID)
	return err
}
