-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE messages ADD COLUMN message_sequence BIGINT NULL;

-- Preserve legacy timestamps while assigning positions in the old history order.
CREATE TRIGGER preserve_messages_updated_at_on_backfill
BEFORE UPDATE ON messages
FOR EACH ROW FOLLOWS update_messages_updated_at
SET NEW.updated_at = IF(OLD.message_sequence IS NULL AND NEW.message_sequence IS NOT NULL, OLD.updated_at, NEW.updated_at);

UPDATE messages AS m
JOIN (
    SELECT id, ROW_NUMBER() OVER (ORDER BY created_at, updated_at, id) AS position
    FROM messages
) AS history_order ON history_order.id = m.id
SET m.message_sequence = history_order.position;

DROP TRIGGER preserve_messages_updated_at_on_backfill;

ALTER TABLE messages
    MODIFY COLUMN message_sequence BIGINT NOT NULL AUTO_INCREMENT,
    ADD UNIQUE INDEX uq_messages_sequence (message_sequence),
    ADD INDEX idx_messages_session_created (session_id, created_at, message_sequence);

-- +goose Down
ALTER TABLE messages
    DROP INDEX idx_messages_session_created,
    DROP COLUMN message_sequence;
