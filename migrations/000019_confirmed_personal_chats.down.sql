DELETE FROM alerts WHERE type = 'personal_chat';

ALTER TABLE alerts
    DROP CONSTRAINT IF EXISTS alerts_type_check,
    ADD CONSTRAINT alerts_type_check
        CHECK (type IN ('no_reply', 'complaint', 'refusal', 'negative', 'urgent', 'custom'));

DROP VIEW IF EXISTS confirmed_personal_chats;
