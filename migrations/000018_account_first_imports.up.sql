CREATE UNIQUE INDEX IF NOT EXISTS uq_accounts_company_id_id ON accounts (company_id, id);

CREATE TABLE IF NOT EXISTS account_first_imports (
    company_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'queued',
    new_chats INTEGER NOT NULL DEFAULT 0,
    new_messages INTEGER NOT NULL DEFAULT 0,
    error VARCHAR(64) NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_token TEXT,
    lease_until TIMESTAMPTZ,
    PRIMARY KEY (company_id, account_id),
    CONSTRAINT fk_account_first_imports_account FOREIGN KEY (company_id, account_id)
        REFERENCES accounts (company_id, id) ON DELETE CASCADE,
    CONSTRAINT chk_account_first_imports_status CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    CONSTRAINT chk_account_first_imports_counts CHECK (new_chats >= 0 AND new_messages >= 0),
    CONSTRAINT chk_account_first_imports_error CHECK (error ~ '^[a-z0-9_]*$'),
    CONSTRAINT chk_account_first_imports_lease CHECK (
        (status = 'running' AND lease_token IS NOT NULL AND lease_token <> '' AND lease_until IS NOT NULL)
        OR (status <> 'running' AND lease_token IS NULL AND lease_until IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_account_first_imports_pending
    ON account_first_imports (updated_at, company_id, account_id)
    WHERE status IN ('queued', 'running');
