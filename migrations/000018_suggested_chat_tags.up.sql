ALTER TABLE chat_tags
    DROP CONSTRAINT IF EXISTS chk_chat_tags_state,
    ADD CONSTRAINT chk_chat_tags_state
        CHECK (state IN ('active', 'muted') OR (state = 'suggested' AND source = 'auto'));
