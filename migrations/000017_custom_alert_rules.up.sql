CREATE TABLE IF NOT EXISTS alert_rules (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    name VARCHAR(80) NOT NULL,
    condition TEXT NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    revision BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_alert_rules_company_id UNIQUE (company_id, id),
    CONSTRAINT chk_alert_rules_name CHECK (char_length(btrim(name)) BETWEEN 1 AND 80),
    CONSTRAINT chk_alert_rules_condition CHECK (char_length(btrim(condition)) BETWEEN 5 AND 500),
    CONSTRAINT chk_alert_rules_revision CHECK (revision > 0)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_alert_rules_company_name_unique
    ON alert_rules (company_id, lower(name));
CREATE INDEX IF NOT EXISTS idx_alert_rules_company_active
    ON alert_rules (company_id, id)
    WHERE is_active;

ALTER TABLE alerts
    ADD COLUMN IF NOT EXISTS rule_id BIGINT,
    ADD COLUMN IF NOT EXISTS rule_name_snapshot VARCHAR(80),
    ADD COLUMN IF NOT EXISTS rule_condition_snapshot TEXT,
    ADD COLUMN IF NOT EXISTS custom_event_message_id BIGINT;

ALTER TABLE alerts
    DROP CONSTRAINT IF EXISTS alerts_type_check,
    DROP CONSTRAINT IF EXISTS fk_alerts_company_rule,
    DROP CONSTRAINT IF EXISTS chk_alerts_custom_fields;

ALTER TABLE alerts
    ADD CONSTRAINT alerts_type_check
        CHECK (type IN ('no_reply', 'complaint', 'refusal', 'negative', 'urgent', 'custom')),
    ADD CONSTRAINT fk_alerts_company_rule
        FOREIGN KEY (company_id, rule_id) REFERENCES alert_rules (company_id, id)
        ON DELETE SET NULL (rule_id),
    ADD CONSTRAINT chk_alerts_custom_fields CHECK (
        (type = 'custom'
            AND rule_name_snapshot IS NOT NULL
            AND char_length(btrim(rule_name_snapshot)) BETWEEN 1 AND 80
            AND rule_condition_snapshot IS NOT NULL
            AND char_length(btrim(rule_condition_snapshot)) BETWEEN 5 AND 500
            AND custom_event_message_id IS NOT NULL
            AND custom_event_message_id > 0)
        OR
        (type <> 'custom'
            AND rule_id IS NULL
            AND rule_name_snapshot IS NULL
            AND rule_condition_snapshot IS NULL
            AND custom_event_message_id IS NULL)
    );

DROP INDEX IF EXISTS idx_alerts_chat_type_active_unique;
CREATE UNIQUE INDEX idx_alerts_chat_type_active_unique
    ON alerts (chat_id, type)
    WHERE resolved_at IS NULL AND type <> 'custom';

CREATE UNIQUE INDEX IF NOT EXISTS idx_alerts_chat_rule_active_unique
    ON alerts (chat_id, rule_id)
    WHERE resolved_at IS NULL AND type = 'custom' AND rule_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_alerts_chat_rule_event_unique
    ON alerts (chat_id, rule_id, custom_event_message_id)
    WHERE type = 'custom' AND rule_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_alerts_company_rule
    ON alerts (company_id, rule_id)
    WHERE rule_id IS NOT NULL;
