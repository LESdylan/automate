CREATE TABLE private_tasks (
  task_id text COLLATE "C" PRIMARY KEY,
  recipe text COLLATE "C" NOT NULL,
  user_id text COLLATE "C" NOT NULL,
  job_id text COLLATE "C" NOT NULL,
  state text COLLATE "C" NOT NULL,
  attempts bigint NOT NULL,
  parts_sent bigint NOT NULL,
  failed boolean NOT NULL,
  result text COLLATE "C" NOT NULL,
  tool text COLLATE "C" NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz,
  expires_at timestamptz NOT NULL,
  version bigint NOT NULL
);

CREATE INDEX private_tasks_state ON private_tasks(state, created_at, task_id);
CREATE INDEX private_tasks_expires ON private_tasks(expires_at, task_id);
