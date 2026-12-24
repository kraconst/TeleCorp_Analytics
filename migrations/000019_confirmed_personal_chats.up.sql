CREATE OR REPLACE VIEW confirmed_personal_chats (chat_id, account_id, company_id) AS
SELECT c.id, c.account_id, a.company_id
FROM chat_tags ct
JOIN chats c ON c.id = ct.chat_id
JOIN accounts a ON a.id = c.account_id
JOIN tags t ON t.id = ct.tag_id AND t.company_id = a.company_id
WHERE t.slug = 'личный-чат'
  AND ct.source = 'manual'
  AND ct.state = 'active';

ALTER TABLE alerts
    DROP CONSTRAINT IF EXISTS alerts_type_check,
    ADD CONSTRAINT alerts_type_check
        CHECK (type IN ('no_reply', 'complaint', 'refusal', 'negative', 'urgent', 'custom', 'personal_chat'));

UPDATE alerts a
SET resolved_at = NOW()
FROM confirmed_personal_chats c
WHERE a.company_id = c.company_id
  AND a.chat_id = c.chat_id
  AND a.type <> 'personal_chat'
  AND a.resolved_at IS NULL;

INSERT INTO alerts (company_id, chat_id, type)
SELECT c.company_id, c.chat_id, 'personal_chat'
FROM confirmed_personal_chats c
WHERE NOT EXISTS (
    SELECT 1
    FROM alerts a
    WHERE a.company_id = c.company_id AND a.chat_id = c.chat_id AND a.type = 'personal_chat'
)
ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL AND type <> 'custom' DO NOTHING;
