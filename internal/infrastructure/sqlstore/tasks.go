package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const taskColumns = "task_id, recipe, user_id, job_id, state, attempts, parts_sent, failed, result, tool, created_at, updated_at, expires_at, version"

func (d Dialect) scanTask(row scanner) (tasks.Task, error) {
	var v tasks.Task
	var state string
	created, updated, expires := d.timeTarget(), d.timeTarget(), d.timeTarget()
	if err := row.Scan(&v.TaskID, &v.Recipe, &v.UserID, &v.JobID, &state, &v.Attempts, &v.PartsSent, &v.Failed, &v.Result, &v.Tool, &created, &updated, &expires, &v.Version); err != nil {
		return tasks.Task{}, err
	}
	v.State = tasks.State(state)
	v.CreatedAt, v.UpdatedAt, v.ExpiresAt = created.instant(), updated.instant(), expires.instant()
	return v, nil
}

func (db *DB) taskRow(ctx context.Context, s session, taskID string) (tasks.Task, bool, error) {
	v, err := db.dialect.scanTask(s.QueryRowContext(ctx, db.stmts.selectTaskLock, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, false, nil
	}
	if err != nil {
		return tasks.Task{}, false, fmt.Errorf("read task: %w", err)
	}
	return v, true, nil
}

func (s store) AddTask(ctx context.Context, task tasks.Task) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := task.Validate(); err != nil {
			return fmt.Errorf("task: %w", err)
		}
		if task.State != tasks.Open {
			return app.ErrConflict
		}
		d := s.db.dialect
		now := d.TimeArg(s.db.now())
		return written(s.db.exec(ctx, tx, s.db.stmts.insertTask,
			task.TaskID, task.Recipe, task.UserID, task.JobID, string(task.State),
			task.Attempts, task.PartsSent, task.Failed, task.Result, task.Tool,
			d.TimeArg(task.CreatedAt), d.TimeArg(task.UpdatedAt), d.TimeArg(task.ExpiresAt),
			now,
		))
	})
}

func (s store) ListTasks(ctx context.Context, state tasks.State, limit int) ([]tasks.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if state != tasks.Open && state != tasks.Done {
		return nil, fmt.Errorf("invalid task state %q", state)
	}
	if limit < 1 || limit > 100 {
		return nil, app.ErrInvalidCursor
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listTasks, string(state), s.db.dialect.TimeArg(s.db.now()), limit)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []tasks.Task
	for rows.Next() {
		v, err := s.db.dialect.scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	return out, nil
}

func (s store) SaveTask(ctx context.Context, task tasks.Task, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := task.Validate(); err != nil {
			return fmt.Errorf("task: %w", err)
		}
		old, ok, err := s.db.taskRow(ctx, tx, task.TaskID)
		if err != nil {
			return err
		}
		if !ok {
			return app.ErrNotFound
		}
		if old.State != task.State || old.Version != expected || expected <= 0 || expected == math.MaxInt64 {
			return app.ErrConflict
		}
		d := s.db.dialect
		return written(s.db.exec(ctx, tx, s.db.stmts.updateTask,
			task.Recipe, task.UserID, task.JobID,
			task.Attempts, task.PartsSent, task.Failed, task.Result, task.Tool,
			d.TimeArg(task.CreatedAt), d.TimeArg(task.UpdatedAt), d.TimeArg(task.ExpiresAt),
			task.TaskID, string(task.State), expected,
		))
	})
}

func (s store) FinishTask(ctx context.Context, task tasks.Task, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, ok, err := s.db.taskRow(ctx, tx, task.TaskID)
		if err != nil {
			return err
		}
		if !ok || old.State != tasks.Open {
			return app.ErrNotFound
		}
		if old.Version != expected || expected <= 0 || expected == math.MaxInt64 {
			return app.ErrConflict
		}
		old.State = tasks.Done
		old.Result = task.Result
		old.Tool = task.Tool
		old.Failed = task.Failed
		old.Attempts = task.Attempts
		old.UpdatedAt = task.UpdatedAt
		if err := old.Validate(); err != nil {
			return fmt.Errorf("task: %w", err)
		}
		return written(s.db.exec(ctx, tx, s.db.stmts.finishTask,
			old.Result, old.Tool, old.Failed, old.Attempts, s.db.dialect.TimeArg(old.UpdatedAt),
			old.TaskID, expected,
		))
	})
}

func (s store) DeleteTask(ctx context.Context, task tasks.Task, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, ok, err := s.db.taskRow(ctx, tx, task.TaskID)
		if err != nil {
			return err
		}
		if !ok || old.State != task.State {
			return app.ErrNotFound
		}
		if old.Version != expected || expected <= 0 {
			return app.ErrConflict
		}
		return written(s.db.exec(ctx, tx, s.db.stmts.deleteTask, task.TaskID, string(task.State), expected))
	})
}
