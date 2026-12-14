DROP INDEX IF EXISTS idx_chat_tags_tag_id_chat_id;
DROP TABLE IF EXISTS chat_tags;
DROP INDEX IF EXISTS idx_tags_company_name;
DROP TABLE IF EXISTS tags;

ALTER TABLE companies
    DROP COLUMN IF EXISTS max_tags_per_chat,
    DROP COLUMN IF EXISTS max_tags_per_company;
