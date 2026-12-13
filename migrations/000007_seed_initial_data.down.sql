-- The seed inserts fixed IDs with ON CONFLICT DO NOTHING and records no
-- provenance. These rows can predate the seed or hold real data and references.
-- Preserve the rows and sequences when rolling back this data migration.
SELECT 1;
