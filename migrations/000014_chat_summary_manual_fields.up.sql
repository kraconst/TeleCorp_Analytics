ALTER TABLE chat_summaries
    ADD COLUMN manual_fields INTEGER NOT NULL DEFAULT 0,
    ADD CONSTRAINT chk_chat_summaries_manual_fields CHECK (manual_fields BETWEEN 0 AND 31);
