ALTER TABLE metric_widgets ADD COLUMN IF NOT EXISTS checked_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_metric_widgets_notify
    ON metric_widgets (id) WHERE query_config #>> '{threshold,notify}' = 'true';

-- Keep the notification snapshot after the original widget is deleted.
CREATE TABLE IF NOT EXISTS metric_notifications (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    widget_id BIGINT NOT NULL,
    title TEXT NOT NULL,
    day DATE NOT NULL,
    unit TEXT NOT NULL,
    op TEXT NOT NULL CHECK (op IN ('lt', 'lte', 'gt', 'gte')),
    threshold DOUBLE PRECISION NOT NULL,
    value DOUBLE PRECISION NOT NULL,
    sample_size BIGINT CHECK (sample_size >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at TIMESTAMPTZ,
    UNIQUE (company_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_metric_notifications_active
    ON metric_notifications (company_id, widget_id) WHERE resolved_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_users_company_id_id ON users (company_id, id);
CREATE TABLE IF NOT EXISTS metric_notification_reads (
    company_id BIGINT NOT NULL,
    notification_id BIGINT NOT NULL,
    -- NULL represents the shared development session without a user record.
    user_id BIGINT,
    UNIQUE NULLS NOT DISTINCT (notification_id, user_id),
    FOREIGN KEY (company_id, notification_id) REFERENCES metric_notifications(company_id, id) ON DELETE CASCADE,
    FOREIGN KEY (company_id, user_id) REFERENCES users(company_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_metric_notification_reads_user
    ON metric_notification_reads (company_id, user_id, notification_id);
