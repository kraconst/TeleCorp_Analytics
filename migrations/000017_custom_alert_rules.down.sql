DELETE FROM alerts WHERE type = 'custom';

DROP INDEX IF EXISTS idx_alerts_company_rule;
DROP INDEX IF EXISTS idx_alerts_chat_rule_event_unique;
DROP INDEX IF EXISTS idx_alerts_chat_rule_active_unique;
DROP INDEX IF EXISTS idx_alerts_chat_type_active_unique;

ALTER TABLE alerts
    DROP CONSTRAINT IF EXISTS chk_alerts_custom_fields,
    DROP CONSTRAINT IF EXISTS fk_alerts_company_rule,
    DROP CONSTRAINT IF EXISTS alerts_type_check,
    ADD CONSTRAINT alerts_type_check
        CHECK (type IN ('no_reply', 'complaint', 'refusal', 'negative', 'urgent'));

ALTER TABLE alerts
    DROP COLUMN IF EXISTS custom_event_message_id,
    DROP COLUMN IF EXISTS rule_condition_snapshot,
    DROP COLUMN IF EXISTS rule_name_snapshot,
    DROP COLUMN IF EXISTS rule_id;

DROP INDEX IF EXISTS idx_alert_rules_company_active;
DROP INDEX IF EXISTS idx_alert_rules_company_name_unique;
DROP TABLE IF EXISTS alert_rules;

CREATE UNIQUE INDEX idx_alerts_chat_type_active_unique
    ON alerts (chat_id, type)
    WHERE resolved_at IS NULL;
