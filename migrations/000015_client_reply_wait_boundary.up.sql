ALTER TABLE chats
    ADD COLUMN reply_wait_closed_through_telegram_id BIGINT,
    ADD CONSTRAINT chk_chats_reply_wait_boundary CHECK (reply_wait_closed_through_telegram_id > 0);
