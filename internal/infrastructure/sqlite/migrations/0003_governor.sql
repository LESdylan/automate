ALTER TABLE governor_state ADD COLUMN opened_periods TEXT;
ALTER TABLE governor_state ADD COLUMN last_acted_at TEXT;
UPDATE governor_state SET opened_periods = (SELECT json_group_object(period_key, json('true')) FROM resource_quotas) WHERE opened_periods IS NULL;
UPDATE resource_usage_ledger SET compact_at = expires_at WHERE buckets IS NOT NULL;
