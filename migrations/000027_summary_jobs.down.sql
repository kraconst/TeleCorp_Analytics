DROP INDEX IF EXISTS idx_summary_jobs_chat_id;
DROP INDEX IF EXISTS idx_summary_jobs_ready;
DROP TABLE IF EXISTS summary_jobs;
DROP SEQUENCE IF EXISTS summary_job_lease_seq;
