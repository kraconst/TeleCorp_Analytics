CREATE TABLE IF NOT EXISTS api_tokens (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    token_hash CHAR(64) NOT NULL,
    last_used_at TIMESTAMPTZ NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_api_tokens_token_hash UNIQUE (token_hash),
    CONSTRAINT chk_api_tokens_expires_at CHECK (expires_at > created_at)
);

CREATE INDEX IF NOT EXISTS idx_api_tokens_company_user ON api_tokens (company_id, user_id);

ALTER TABLE access_logs
    ADD COLUMN IF NOT EXISTS api_token_id BIGINT NULL REFERENCES api_tokens(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_access_logs_api_token_id
    ON access_logs (api_token_id) WHERE api_token_id IS NOT NULL;
