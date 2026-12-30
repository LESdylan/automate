ALTER TABLE governor_state ADD COLUMN latest_ledger_day TEXT;
ALTER TABLE governor_state ADD COLUMN last_recovery TEXT;
UPDATE governor_state SET latest_ledger_day = (SELECT '"' || MAX(day) || 'T00:00:00Z"' FROM resource_usage_ledger) WHERE latest_ledger_day IS NULL;
