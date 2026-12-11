-- +goose Up
-- Child session IDs combine a message UUID and a provider tool call ID.
ALTER TABLE files DROP FOREIGN KEY fk_files_session;
ALTER TABLE messages DROP FOREIGN KEY fk_messages_session;
ALTER TABLE read_files DROP FOREIGN KEY fk_read_files_session;

ALTER TABLE sessions
    MODIFY COLUMN id VARCHAR(191) NOT NULL,
    MODIFY COLUMN parent_session_id VARCHAR(191) NULL;
ALTER TABLE files
    MODIFY COLUMN session_id VARCHAR(191) NOT NULL,
    ADD CONSTRAINT fk_files_session FOREIGN KEY (session_id) REFERENCES sessions (id) ON DELETE CASCADE;
ALTER TABLE messages
    MODIFY COLUMN session_id VARCHAR(191) NOT NULL,
    ADD CONSTRAINT fk_messages_session FOREIGN KEY (session_id) REFERENCES sessions (id) ON DELETE CASCADE;
ALTER TABLE read_files
    MODIFY COLUMN session_id VARCHAR(191) NOT NULL,
    ADD CONSTRAINT fk_read_files_session FOREIGN KEY (session_id) REFERENCES sessions (id) ON DELETE CASCADE;

-- +goose Down
-- Keep the wider identifiers because saved child sessions can exceed 36 characters.
SELECT 1;
