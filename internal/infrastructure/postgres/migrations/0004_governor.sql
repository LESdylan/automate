ALTER TABLE governor_state ADD COLUMN opened_periods TEXT;
ALTER TABLE governor_state ADD COLUMN last_acted_at TEXT;
UPDATE governor_state SET opened_periods = (SELECT json_object_agg(period_key, true)::text FROM resource_quotas);
UPDATE resource_usage_ledger SET compact_at = expires_at WHERE buckets IS NOT NULL;
