-- Repair schemas where migration 000008 mistook another table's constraints
-- for the constraints on the accounts table in the active schema.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'accounts'::regclass AND conname = 'uq_accounts_company_phone'
    ) THEN
        ALTER TABLE accounts
        ADD CONSTRAINT uq_accounts_company_phone UNIQUE (company_id, phone);
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'accounts'::regclass AND conname = 'chk_accounts_status'
    ) THEN
        ALTER TABLE accounts
        ADD CONSTRAINT chk_accounts_status
        CHECK (status IN ('connecting', 'active', 'disconnected', 'banned'));
    END IF;
END $$;
