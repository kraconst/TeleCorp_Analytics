CREATE TABLE IF NOT EXISTS metric_widgets (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    title VARCHAR(120) NOT NULL,
    chart_type VARCHAR(16) NOT NULL,
    position INT NOT NULL DEFAULT 0,
    query_config JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_metric_widgets_title CHECK (char_length(btrim(title)) BETWEEN 1 AND 120),
    CONSTRAINT chk_metric_widgets_chart_type CHECK (chart_type IN ('kpi', 'bar', 'line', 'table')),
    CONSTRAINT chk_metric_widgets_position CHECK (position >= 0),
    CONSTRAINT chk_metric_widgets_query_config CHECK (jsonb_typeof(query_config) = 'object')
);

CREATE INDEX IF NOT EXISTS idx_metric_widgets_company_pos
    ON metric_widgets (company_id, position, id);
