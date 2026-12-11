package db

import "context"

// ListMessagesFrom returns the anchor and its successors in one session, or
// the full history when the anchor is empty.
// The insertion order breaks ties in the second-resolution timestamps.
func (q *Queries) ListMessagesFrom(ctx context.Context, sessionID, anchorID string) ([]Message, error) {
	order := "rowid"
	if q.dialect == dialectMySQL {
		order = "message_sequence"
	}
	columns := `SELECT m.id, m.session_id, m.role, m.parts, m.model, m.created_at, m.updated_at,
       m.finished_at, m.provider, m.is_summary_message`
	query := columns + " FROM messages AS m WHERE m.session_id = ?"
	args := []any{sessionID}
	if anchorID != "" {
		query = columns + `
FROM messages AS anchor
JOIN messages AS m ON m.session_id = anchor.session_id
    AND m.created_at >= anchor.created_at
    AND (m.created_at > anchor.created_at OR m.` + order + ` >= anchor.` + order + `)
WHERE anchor.id = ? AND anchor.session_id = ?`
		args = []any{anchorID, sessionID}
	}
	query += " ORDER BY m.created_at, m." + order
	rows, err := q.query(ctx, nil, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Parts, &m.Model, &m.CreatedAt,
			&m.UpdatedAt, &m.FinishedAt, &m.Provider, &m.IsSummaryMessage); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}
