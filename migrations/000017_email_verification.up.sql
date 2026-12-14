CREATE TABLE IF NOT EXISTS email_registrations (
    key_hash VARCHAR(64) PRIMARY KEY,
    email VARCHAR(255) NOT NULL,
    code_mac VARCHAR(64) NOT NULL,
    company_name VARCHAR(255) NOT NULL,
    owner_name VARCHAR(255) NOT NULL,
    timezone VARCHAR(64) NOT NULL,
    no_reply_threshold BIGINT NOT NULL,
    password_hash VARCHAR(255) NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    resend_at TIMESTAMPTZ NOT NULL,
    session_expires_at TIMESTAMPTZ NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    consumed_at TIMESTAMPTZ,
    CONSTRAINT chk_email_registrations_key_hash CHECK (key_hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT chk_email_registrations_email CHECK (email <> '' AND email = lower(btrim(email))),
    CONSTRAINT chk_email_registrations_expiration CHECK (resend_at <= expires_at AND expires_at <= session_expires_at),
    CONSTRAINT chk_email_registrations_attempts CHECK (attempts BETWEEN 0 AND 5),
    CONSTRAINT chk_email_registrations_credentials CHECK (
        (consumed_at IS NULL AND code_mac ~ '^[0-9a-f]{64}$' AND password_hash <> '')
        OR (consumed_at IS NOT NULL AND code_mac = '' AND password_hash = '')
    )
);

CREATE INDEX IF NOT EXISTS idx_email_registrations_email ON email_registrations (email);
CREATE INDEX IF NOT EXISTS idx_email_registrations_session_expires_at ON email_registrations (session_expires_at);

CREATE UNIQUE INDEX IF NOT EXISTS uq_employees_company_id_id ON employees (company_id, id);

CREATE TABLE IF NOT EXISTS email_invitations (
    key_hash VARCHAR(64) PRIMARY KEY,
    email VARCHAR(255) NOT NULL,
    company_id BIGINT NOT NULL,
    employee_id BIGINT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    sent_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    CONSTRAINT fk_email_invitations_employee FOREIGN KEY (company_id, employee_id)
        REFERENCES employees (company_id, id) ON DELETE CASCADE,
    CONSTRAINT chk_email_invitations_key_hash CHECK (key_hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT chk_email_invitations_email CHECK (email <> '' AND email = lower(btrim(email))),
    CONSTRAINT chk_email_invitations_expiration CHECK (sent_at < expires_at)
);

CREATE INDEX IF NOT EXISTS idx_email_invitations_employee_sent_at
    ON email_invitations (company_id, employee_id, sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_email_invitations_email ON email_invitations (email);
CREATE INDEX IF NOT EXISTS idx_email_invitations_expires_at ON email_invitations (expires_at);

CREATE TABLE IF NOT EXISTS email_delivery_limits (
    recipient_hash VARCHAR(64) PRIMARY KEY,
    resend_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT chk_email_delivery_limits_recipient_hash CHECK (recipient_hash ~ '^[0-9a-f]{64}$')
);

CREATE INDEX IF NOT EXISTS idx_email_delivery_limits_resend_at ON email_delivery_limits (resend_at);
