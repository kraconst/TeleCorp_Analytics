CREATE INDEX IF NOT EXISTS idx_alerts_company_resolved
    ON alerts (company_id, resolved_at DESC, id DESC)
    WHERE resolved_at IS NOT NULL;
