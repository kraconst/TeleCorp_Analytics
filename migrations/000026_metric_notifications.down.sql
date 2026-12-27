DROP TABLE IF EXISTS metric_notification_reads;
DROP INDEX IF EXISTS uq_users_company_id_id;
DROP TABLE IF EXISTS metric_notifications;
DROP INDEX IF EXISTS idx_metric_widgets_notify;
ALTER TABLE IF EXISTS metric_widgets DROP COLUMN IF EXISTS checked_at;
