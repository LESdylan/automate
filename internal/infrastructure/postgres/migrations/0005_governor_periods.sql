ALTER TABLE resource_reservations ADD COLUMN start_blocked boolean NOT NULL DEFAULT false;

INSERT INTO governor_state (state_key, mode, reason, pause_paused, pause_manual, pause_reason, pause_actor, snapshot_period, version)
SELECT 'GOVERNOR', '', '', false, false, '', '', '', 1
WHERE EXISTS (SELECT 1 FROM resource_reservations) OR EXISTS (SELECT 1 FROM resource_quotas)
ON CONFLICT (state_key) DO NOTHING;

UPDATE governor_state
SET opened_periods = (COALESCE(opened_periods::jsonb, '{}') || COALESCE((
  SELECT jsonb_object_agg(period_key, true) FROM (
    SELECT period_key FROM resource_quotas
    UNION
    SELECT p.period FROM resource_reservations CROSS JOIN LATERAL json_array_elements_text(periods::json) AS p(period)
  ) AS known_periods
), '{}'))::text
WHERE state_key = 'GOVERNOR';

UPDATE resource_usage_ledger SET compact_at = (day::date + 8)::timestamp AT TIME ZONE 'UTC' WHERE buckets IS NOT NULL;
