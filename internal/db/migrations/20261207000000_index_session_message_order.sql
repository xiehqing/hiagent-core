-- +goose Up
CREATE INDEX idx_messages_session_created ON messages (session_id, created_at);

-- +goose Down
DROP INDEX idx_messages_session_created;
