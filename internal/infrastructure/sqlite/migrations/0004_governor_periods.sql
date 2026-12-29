ALTER TABLE resource_reservations ADD COLUMN start_blocked INTEGER NOT NULL DEFAULT 0;

INSERT INTO governor_state (state_key, mode, reason, pause_paused, pause_manual, pause_reason, pause_actor, snapshot_period, version)
SELECT 'GOVERNOR', '', '', 0, 0, '', '', '', 1
WHERE NOT EXISTS (SELECT 1 FROM governor_state WHERE state_key = 'GOVERNOR')
  AND (EXISTS (SELECT 1 FROM resource_reservations) OR EXISTS (SELECT 1 FROM resource_quotas));

UPDATE governor_state
SET opened_periods = json_patch(COALESCE(opened_periods, '{}'), (
  SELECT json_group_object(period_key, json('true')) FROM (
    SELECT period_key FROM resource_quotas
    UNION
    SELECT p.value FROM resource_reservations AS r, json_each(r.periods) AS p
  )
))
WHERE state_key = 'GOVERNOR';

UPDATE resource_usage_ledger SET compact_at = unixepoch(day, '+8 days') * 1000 WHERE buckets IS NOT NULL;
