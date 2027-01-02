CREATE TABLE private_tasks (
  task_id TEXT PRIMARY KEY,
  recipe TEXT NOT NULL,
  user_id TEXT NOT NULL,
  job_id TEXT NOT NULL,
  state TEXT NOT NULL,
  attempts INTEGER NOT NULL,
  parts_sent INTEGER NOT NULL,
  failed INTEGER NOT NULL,
  result TEXT NOT NULL,
  tool TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER,
  expires_at INTEGER NOT NULL,
  version INTEGER NOT NULL
);

CREATE INDEX private_tasks_state ON private_tasks(state, created_at, task_id);
CREATE INDEX private_tasks_expires ON private_tasks(expires_at, task_id);
