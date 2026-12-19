DROP INDEX IF EXISTS idx_access_logs_api_token_id;
ALTER TABLE access_logs DROP COLUMN IF EXISTS api_token_id;
DROP INDEX IF EXISTS idx_api_tokens_company_user;
DROP TABLE IF EXISTS api_tokens;
