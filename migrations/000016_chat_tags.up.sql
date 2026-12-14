ALTER TABLE companies
    ADD COLUMN IF NOT EXISTS max_tags_per_company INTEGER NOT NULL DEFAULT 100
        CONSTRAINT chk_companies_max_tags_per_company CHECK (max_tags_per_company BETWEEN 1 AND 500),
    ADD COLUMN IF NOT EXISTS max_tags_per_chat INTEGER NOT NULL DEFAULT 20
        CONSTRAINT chk_companies_max_tags_per_chat CHECK (max_tags_per_chat BETWEEN 1 AND 100);

CREATE TABLE IF NOT EXISTS tags (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    name VARCHAR(64) NOT NULL,
    slug VARCHAR(64) NOT NULL,
    color VARCHAR(16) NOT NULL DEFAULT 'slate',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_tags_company_slug UNIQUE (company_id, slug),
    CONSTRAINT chk_tags_name CHECK (char_length(btrim(name)) BETWEEN 1 AND 64),
    CONSTRAINT chk_tags_slug CHECK (char_length(slug) BETWEEN 1 AND 64),
    CONSTRAINT chk_tags_color CHECK (color IN ('slate', 'blue', 'emerald', 'amber', 'red', 'violet', 'orange'))
);

CREATE INDEX IF NOT EXISTS idx_tags_company_name ON tags (company_id, name, id);

CREATE TABLE IF NOT EXISTS chat_tags (
    chat_id BIGINT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    tag_id BIGINT NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    source VARCHAR(16) NOT NULL DEFAULT 'manual',
    state VARCHAR(16) NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (chat_id, tag_id),
    CONSTRAINT chk_chat_tags_source CHECK (source IN ('manual', 'auto')),
    CONSTRAINT chk_chat_tags_state CHECK (state IN ('active', 'muted'))
);

CREATE INDEX IF NOT EXISTS idx_chat_tags_tag_id_chat_id ON chat_tags (tag_id, chat_id);
