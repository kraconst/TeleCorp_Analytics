CREATE TABLE IF NOT EXISTS search_index_outbox (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    attempts INT NOT NULL DEFAULT 0,
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_search_index_outbox_message_id UNIQUE (message_id),
    CONSTRAINT chk_search_index_outbox_attempts CHECK (attempts >= 0)
);

CREATE INDEX IF NOT EXISTS idx_search_outbox_pending ON search_index_outbox ((attempts > 0), next_retry_at, id);
CREATE INDEX IF NOT EXISTS idx_search_outbox_company ON search_index_outbox (company_id);
