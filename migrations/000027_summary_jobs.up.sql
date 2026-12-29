CREATE SEQUENCE IF NOT EXISTS summary_job_lease_seq;

CREATE TABLE IF NOT EXISTS summary_jobs (
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    chat_id BIGINT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    lease_id BIGINT,
    lease_until TIMESTAMPTZ,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    failed_at TIMESTAMPTZ,
    PRIMARY KEY (company_id, chat_id),
    CONSTRAINT chk_summary_jobs_lease CHECK ((lease_id IS NULL) = (lease_until IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_summary_jobs_ready
    ON summary_jobs (available_at, company_id, chat_id) WHERE failed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_summary_jobs_chat_id ON summary_jobs (chat_id);
