CREATE TABLE sources (
  source_id text COLLATE "C" PRIMARY KEY,
  company_id text COLLATE "C" NOT NULL,
  company_name text COLLATE "C" NOT NULL,
  provider text COLLATE "C" NOT NULL,
  token text COLLATE "C" NOT NULL,
  host text COLLATE "C" NOT NULL,
  board_url text COLLATE "C" NOT NULL,
  geographic_coverage text COLLATE "C",
  enabled boolean NOT NULL,
  priority text COLLATE "C" NOT NULL,
  state text COLLATE "C" NOT NULL,
  access_restrictions text COLLATE "C",
  last_successful_at timestamptz,
  last_attempted_at timestamptz,
  next_scheduled_at timestamptz,
  polling_interval bigint NOT NULL,
  failure_count bigint NOT NULL,
  relevant_job_rate double precision,
  publication_frequency double precision,
  reliability double precision,
  ranked_at timestamptz,
  cooldown_until timestamptz,
  baseline_complete boolean NOT NULL,
  sync_pending boolean NOT NULL,
  cache_pages text COLLATE "C",
  cache_snapshot_hash text COLLATE "C",
  version bigint NOT NULL
);

CREATE INDEX sources_company ON sources(company_id, source_id);

CREATE TABLE companies (
  company_id text COLLATE "C" PRIMARY KEY,
  name text COLLATE "C" NOT NULL,
  countries text COLLATE "C",
  restrictions text COLLATE "C",
  version bigint NOT NULL
);

CREATE TABLE source_memberships (
  source_id text COLLATE "C" NOT NULL,
  external_id text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  content_hash text COLLATE "C" NOT NULL,
  state text COLLATE "C" NOT NULL,
  alias_of text COLLATE "C",
  ended_at timestamptz,
  pending_match boolean NOT NULL,
  silent boolean NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (source_id, external_id)
);

CREATE INDEX source_memberships_job ON source_memberships(job_id, source_id);
CREATE INDEX source_memberships_ended ON source_memberships(ended_at, source_id, external_id);

CREATE TABLE jobs (
  job_id text COLLATE "C" PRIMARY KEY,
  external_id text COLLATE "C" NOT NULL,
  source_id text COLLATE "C" NOT NULL,
  company_id text COLLATE "C" NOT NULL,
  company_name text COLLATE "C" NOT NULL,
  original_application_url text COLLATE "C",
  canonical_url text COLLATE "C",
  title text COLLATE "C",
  excerpt text COLLATE "C",
  required_skills text COLLATE "C",
  preferred_skills text COLLATE "C",
  experience_min_years double precision,
  experience_max_years double precision,
  seniority text COLLATE "C",
  employment_type text COLLATE "C",
  category text COLLATE "C",
  languages text COLLATE "C",
  location text COLLATE "C",
  country text COLLATE "C",
  remote_policy text COLLATE "C",
  remote_eligibility_restrictions text COLLATE "C",
  salary_min text COLLATE "C",
  salary_max text COLLATE "C",
  currency text COLLATE "C",
  salary_period text COLLATE "C",
  published_at timestamptz,
  provider_updated_at timestamptz,
  first_observed_at timestamptz NOT NULL,
  last_observed_at timestamptz NOT NULL,
  last_updated_at timestamptz NOT NULL,
  content_hash text COLLATE "C" NOT NULL,
  status text COLLATE "C" NOT NULL,
  expired_at timestamptz,
  expires_at timestamptz,
  repost_of text COLLATE "C",
  possible_duplicate_of text COLLATE "C",
  version bigint NOT NULL
);

CREATE INDEX jobs_company_hash ON jobs(company_id, content_hash, job_id);
CREATE INDEX jobs_expires ON jobs(expires_at, job_id);
CREATE INDEX jobs_expired ON jobs(expired_at, job_id);

CREATE TABLE dedup_keys (
  kind text COLLATE "C" NOT NULL,
  hash text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (kind, hash, job_id)
);

CREATE TABLE users (
  user_id text COLLATE "C" PRIMARY KEY,
  telegram_user_id text COLLATE "C" NOT NULL UNIQUE,
  chat_id text COLLATE "C",
  enabled boolean NOT NULL,
  version bigint NOT NULL
);

CREATE TABLE candidate_profiles (
  user_id text COLLATE "C" PRIMARY KEY,
  categories text COLLATE "C",
  titles text COLLATE "C",
  skills text COLLATE "C",
  experience_years double precision,
  seniority text COLLATE "C",
  languages text COLLATE "C",
  countries text COLLATE "C",
  remote_eligibility text COLLATE "C",
  version bigint NOT NULL
);

CREATE TABLE user_preferences (
  user_id text COLLATE "C" PRIMARY KEY,
  company_ids text COLLATE "C",
  employment_types text COLLATE "C",
  locations text COLLATE "C",
  remote_policies text COLLATE "C",
  hard_dimensions text COLLATE "C",
  weights text COLLATE "C",
  threshold double precision NOT NULL,
  alerts_enabled boolean NOT NULL,
  version bigint NOT NULL
);

CREATE TABLE job_matches (
  user_id text COLLATE "C" NOT NULL,
  inverted_time text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  job_hash text COLLATE "C" NOT NULL,
  profile_version bigint NOT NULL,
  preferences_version bigint NOT NULL,
  verdicts text COLLATE "C",
  score double precision NOT NULL,
  rejected boolean NOT NULL,
  explanation text COLLATE "C" NOT NULL,
  matched_skills text COLLATE "C",
  missing_skills text COLLATE "C",
  intent_id text COLLATE "C",
  notification text COLLATE "C",
  version bigint NOT NULL,
  PRIMARY KEY (user_id, inverted_time, job_id)
);

CREATE UNIQUE INDEX job_matches_job ON job_matches(user_id, job_id);

CREATE TABLE applications (
  user_id text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  state text COLLATE "C" NOT NULL,
  changed_at timestamptz NOT NULL,
  history text COLLATE "C" NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (user_id, job_id)
);

CREATE INDEX applications_state ON applications(user_id, state, job_id);

CREATE TABLE user_feedback (
  user_id text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  preference text COLLATE "C" NOT NULL,
  changed_at timestamptz NOT NULL,
  action_id text COLLATE "C" NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (user_id, job_id)
);

CREATE TABLE notification_outbox (
  due_at timestamptz NOT NULL,
  id text COLLATE "C" NOT NULL,
  user_id text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  match_key text COLLATE "C" NOT NULL,
  attempts bigint NOT NULL,
  dispatch_state text COLLATE "C" NOT NULL,
  payload text COLLATE "C" NOT NULL,
  expires_at timestamptz NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (due_at, id)
);

CREATE UNIQUE INDEX notification_outbox_id ON notification_outbox(id);
CREATE INDEX notification_outbox_expires ON notification_outbox(expires_at, id);

CREATE TABLE notification_intents (
  id text COLLATE "C" PRIMARY KEY,
  digest bytea NOT NULL,
  expires_at timestamptz NOT NULL
);

CREATE INDEX notification_intents_expires ON notification_intents(expires_at, id);

CREATE TABLE integration_events (
  id text COLLATE "C" PRIMARY KEY,
  type text COLLATE "C" NOT NULL,
  schema_version bigint NOT NULL,
  occurred_at timestamptz NOT NULL,
  correlation_id text COLLATE "C" NOT NULL,
  user_id text COLLATE "C",
  idempotency_key text COLLATE "C" NOT NULL UNIQUE,
  payload bytea NOT NULL,
  expires_at timestamptz NOT NULL
);

CREATE INDEX integration_events_expires ON integration_events(expires_at, id);

CREATE TABLE system_state (
  state_key text COLLATE "C" PRIMARY KEY,
  paused boolean NOT NULL,
  manual_pause boolean NOT NULL,
  reason text COLLATE "C",
  actor text COLLATE "C",
  changed_at timestamptz,
  mode text COLLATE "C" NOT NULL,
  margin_since timestamptz,
  notice_version bigint,
  event_count bigint NOT NULL,
  host_cooldowns text COLLATE "C",
  events_lost_through text COLLATE "C" NOT NULL,
  version bigint NOT NULL
);

CREATE TABLE scheduler_leases (
  name text COLLATE "C" PRIMARY KEY,
  owner text COLLATE "C",
  fence bigint NOT NULL,
  acquired_at timestamptz NOT NULL,
  valid_until timestamptz NOT NULL,
  version bigint NOT NULL
);

CREATE TABLE cursors (
  consumer text COLLATE "C" PRIMARY KEY,
  after_id text COLLATE "C",
  version bigint NOT NULL
);

CREATE TABLE telegram_offsets (
  bot_key text COLLATE "C" PRIMARY KEY,
  next_update_id bigint,
  version bigint NOT NULL
);

CREATE TABLE governor_state (
  state_key text COLLATE "C" PRIMARY KEY,
  mode text COLLATE "C" NOT NULL,
  reason text COLLATE "C" NOT NULL,
  margin_since timestamptz,
  pause_paused boolean NOT NULL,
  pause_manual boolean NOT NULL,
  pause_reason text COLLATE "C" NOT NULL,
  pause_actor text COLLATE "C" NOT NULL,
  pause_changed_at timestamptz,
  snapshot_period text COLLATE "C" NOT NULL,
  snapshot_sampled_at timestamptz,
  snapshot_actual text COLLATE "C",
  snapshot_forecast text COLLATE "C",
  snapshot_limits text COLLATE "C",
  version bigint NOT NULL
);

CREATE TABLE resource_quotas (
  period_key text COLLATE "C" PRIMARY KEY,
  claimed text COLLATE "C",
  used text COLLATE "C",
  version bigint NOT NULL
);

CREATE TABLE resource_reservations (
  reservation_id text COLLATE "C" PRIMARY KEY,
  periods text COLLATE "C" NOT NULL,
  reserved text COLLATE "C" NOT NULL,
  actual text COLLATE "C",
  state text COLLATE "C" NOT NULL,
  emergency boolean NOT NULL,
  valid_until timestamptz NOT NULL,
  started_at timestamptz,
  settled_at timestamptz,
  expires_at timestamptz
);

CREATE INDEX resource_reservations_open ON resource_reservations(state, valid_until, reservation_id);
CREATE INDEX resource_reservations_expires ON resource_reservations(expires_at, reservation_id);

CREATE TABLE resource_usage_ledger (
  month text COLLATE "C" NOT NULL,
  day text COLLATE "C" NOT NULL,
  totals text COLLATE "C" NOT NULL,
  buckets text COLLATE "C",
  expires_at timestamptz NOT NULL,
  compact_at timestamptz NOT NULL,
  PRIMARY KEY (month, day)
);

CREATE INDEX resource_usage_ledger_expires ON resource_usage_ledger(expires_at, month, day);
CREATE INDEX resource_usage_ledger_compact ON resource_usage_ledger(compact_at, month, day);
