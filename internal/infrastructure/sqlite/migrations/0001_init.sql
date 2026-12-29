CREATE TABLE sources (
  source_id TEXT PRIMARY KEY,
  company_id TEXT NOT NULL,
  company_name TEXT NOT NULL,
  provider TEXT NOT NULL,
  token TEXT NOT NULL,
  host TEXT NOT NULL,
  board_url TEXT NOT NULL,
  geographic_coverage TEXT,
  enabled INTEGER NOT NULL,
  priority TEXT NOT NULL,
  state TEXT NOT NULL,
  access_restrictions TEXT,
  last_successful_at INTEGER,
  last_attempted_at INTEGER,
  next_scheduled_at INTEGER,
  polling_interval INTEGER NOT NULL,
  failure_count INTEGER NOT NULL,
  relevant_job_rate REAL,
  publication_frequency REAL,
  reliability REAL,
  ranked_at INTEGER,
  cooldown_until INTEGER,
  baseline_complete INTEGER NOT NULL,
  sync_pending INTEGER NOT NULL,
  cache_pages TEXT,
  cache_snapshot_hash TEXT,
  version INTEGER NOT NULL
);

CREATE INDEX sources_company ON sources(company_id, source_id);

CREATE TABLE companies (
  company_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  countries TEXT,
  restrictions TEXT,
  version INTEGER NOT NULL
);

CREATE TABLE source_memberships (
  source_id TEXT NOT NULL,
  external_id TEXT NOT NULL,
  job_id TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  state TEXT NOT NULL,
  alias_of TEXT,
  ended_at INTEGER,
  pending_match INTEGER NOT NULL,
  silent INTEGER NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (source_id, external_id)
);

CREATE INDEX source_memberships_job ON source_memberships(job_id, source_id);
CREATE INDEX source_memberships_ended ON source_memberships(ended_at, source_id, external_id);

CREATE TABLE jobs (
  job_id TEXT PRIMARY KEY,
  external_id TEXT NOT NULL,
  source_id TEXT NOT NULL,
  company_id TEXT NOT NULL,
  company_name TEXT NOT NULL,
  original_application_url TEXT,
  canonical_url TEXT,
  title TEXT,
  excerpt TEXT,
  required_skills TEXT,
  preferred_skills TEXT,
  experience_min_years REAL,
  experience_max_years REAL,
  seniority TEXT,
  employment_type TEXT,
  category TEXT,
  languages TEXT,
  location TEXT,
  country TEXT,
  remote_policy TEXT,
  remote_eligibility_restrictions TEXT,
  salary_min TEXT,
  salary_max TEXT,
  currency TEXT,
  salary_period TEXT,
  published_at INTEGER,
  provider_updated_at INTEGER,
  first_observed_at INTEGER NOT NULL,
  last_observed_at INTEGER NOT NULL,
  last_updated_at INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  status TEXT NOT NULL,
  expired_at INTEGER,
  expires_at INTEGER,
  repost_of TEXT,
  possible_duplicate_of TEXT,
  version INTEGER NOT NULL
);

CREATE INDEX jobs_company_hash ON jobs(company_id, content_hash, job_id);
CREATE INDEX jobs_expires ON jobs(expires_at, job_id);
CREATE INDEX jobs_expired ON jobs(expired_at, job_id);

CREATE TABLE dedup_keys (
  kind TEXT NOT NULL,
  hash TEXT NOT NULL,
  job_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (kind, hash, job_id)
);

CREATE TABLE users (
  user_id TEXT PRIMARY KEY,
  telegram_user_id TEXT NOT NULL UNIQUE,
  chat_id TEXT,
  enabled INTEGER NOT NULL,
  version INTEGER NOT NULL
);

CREATE TABLE candidate_profiles (
  user_id TEXT PRIMARY KEY,
  categories TEXT,
  titles TEXT,
  skills TEXT,
  experience_years REAL,
  seniority TEXT,
  languages TEXT,
  countries TEXT,
  remote_eligibility TEXT,
  version INTEGER NOT NULL
);

CREATE TABLE user_preferences (
  user_id TEXT PRIMARY KEY,
  company_ids TEXT,
  employment_types TEXT,
  locations TEXT,
  remote_policies TEXT,
  hard_dimensions TEXT,
  weights TEXT,
  threshold REAL NOT NULL,
  alerts_enabled INTEGER NOT NULL,
  version INTEGER NOT NULL
);

CREATE TABLE job_matches (
  user_id TEXT NOT NULL,
  inverted_time TEXT NOT NULL,
  job_id TEXT NOT NULL,
  job_hash TEXT NOT NULL,
  profile_version INTEGER NOT NULL,
  preferences_version INTEGER NOT NULL,
  verdicts TEXT,
  score REAL NOT NULL,
  rejected INTEGER NOT NULL,
  explanation TEXT NOT NULL,
  matched_skills TEXT,
  missing_skills TEXT,
  intent_id TEXT,
  notification TEXT,
  version INTEGER NOT NULL,
  PRIMARY KEY (user_id, inverted_time, job_id)
);

CREATE UNIQUE INDEX job_matches_job ON job_matches(user_id, job_id);

CREATE TABLE applications (
  user_id TEXT NOT NULL,
  job_id TEXT NOT NULL,
  state TEXT NOT NULL,
  changed_at INTEGER NOT NULL,
  history TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (user_id, job_id)
);

CREATE INDEX applications_state ON applications(user_id, state, job_id);

CREATE TABLE user_feedback (
  user_id TEXT NOT NULL,
  job_id TEXT NOT NULL,
  preference TEXT NOT NULL,
  changed_at INTEGER NOT NULL,
  action_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (user_id, job_id)
);

CREATE TABLE notification_outbox (
  due_at INTEGER NOT NULL,
  id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  job_id TEXT NOT NULL,
  match_key TEXT NOT NULL,
  attempts INTEGER NOT NULL,
  dispatch_state TEXT NOT NULL,
  payload TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (due_at, id)
);

CREATE UNIQUE INDEX notification_outbox_id ON notification_outbox(id);
CREATE INDEX notification_outbox_expires ON notification_outbox(expires_at, id);

CREATE TABLE notification_intents (
  id TEXT PRIMARY KEY,
  digest BLOB NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE INDEX notification_intents_expires ON notification_intents(expires_at, id);

CREATE TABLE integration_events (
  id TEXT PRIMARY KEY,
  type TEXT NOT NULL,
  schema_version INTEGER NOT NULL,
  occurred_at INTEGER NOT NULL,
  correlation_id TEXT NOT NULL,
  user_id TEXT,
  idempotency_key TEXT NOT NULL UNIQUE,
  payload BLOB NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE INDEX integration_events_expires ON integration_events(expires_at, id);

CREATE TABLE system_state (
  state_key TEXT PRIMARY KEY,
  paused INTEGER NOT NULL,
  manual_pause INTEGER NOT NULL,
  reason TEXT,
  actor TEXT,
  changed_at INTEGER,
  mode TEXT NOT NULL,
  margin_since INTEGER,
  notice_version INTEGER,
  event_count INTEGER NOT NULL,
  host_cooldowns TEXT,
  events_lost_through TEXT NOT NULL,
  version INTEGER NOT NULL
);

CREATE TABLE scheduler_leases (
  name TEXT PRIMARY KEY,
  owner TEXT,
  fence INTEGER NOT NULL,
  acquired_at INTEGER NOT NULL,
  valid_until INTEGER NOT NULL,
  version INTEGER NOT NULL
);

CREATE TABLE cursors (
  consumer TEXT PRIMARY KEY,
  after_id TEXT,
  version INTEGER NOT NULL
);

CREATE TABLE telegram_offsets (
  bot_key TEXT PRIMARY KEY,
  next_update_id INTEGER,
  version INTEGER NOT NULL
);

CREATE TABLE governor_state (
  state_key TEXT PRIMARY KEY,
  mode TEXT NOT NULL,
  reason TEXT NOT NULL,
  margin_since INTEGER,
  pause_paused INTEGER NOT NULL,
  pause_manual INTEGER NOT NULL,
  pause_reason TEXT NOT NULL,
  pause_actor TEXT NOT NULL,
  pause_changed_at INTEGER,
  snapshot_period TEXT NOT NULL,
  snapshot_sampled_at INTEGER,
  snapshot_actual TEXT,
  snapshot_forecast TEXT,
  snapshot_limits TEXT,
  version INTEGER NOT NULL
);

CREATE TABLE resource_quotas (
  period_key TEXT PRIMARY KEY,
  claimed TEXT,
  used TEXT,
  version INTEGER NOT NULL
);

CREATE TABLE resource_reservations (
  reservation_id TEXT PRIMARY KEY,
  periods TEXT NOT NULL,
  reserved TEXT NOT NULL,
  actual TEXT,
  state TEXT NOT NULL,
  emergency INTEGER NOT NULL,
  valid_until INTEGER NOT NULL,
  started_at INTEGER,
  settled_at INTEGER,
  expires_at INTEGER
);

CREATE INDEX resource_reservations_open ON resource_reservations(state, valid_until, reservation_id);
CREATE INDEX resource_reservations_expires ON resource_reservations(expires_at, reservation_id);

CREATE TABLE resource_usage_ledger (
  month TEXT NOT NULL,
  day TEXT NOT NULL,
  totals TEXT NOT NULL,
  buckets TEXT,
  expires_at INTEGER NOT NULL,
  compact_at INTEGER NOT NULL,
  PRIMARY KEY (month, day)
);

CREATE INDEX resource_usage_ledger_expires ON resource_usage_ledger(expires_at, month, day);
CREATE INDEX resource_usage_ledger_compact ON resource_usage_ledger(compact_at, month, day);
