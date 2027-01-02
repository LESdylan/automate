package dynamodb

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	openTaskPK = "TASK#OPEN"
	doneTaskPK = "TASK#DONE"
)

var _ app.TaskStore = (*Store)(nil)

func taskPK(state tasks.State) (string, error) {
	switch state {
	case tasks.Open:
		return openTaskPK, nil
	case tasks.Done:
		return doneTaskPK, nil
	default:
		return "", fmt.Errorf("invalid task state %q", state)
	}
}

func (s *Store) AddTask(ctx context.Context, task tasks.Task) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	if task.State != tasks.Open {
		return app.ErrConflict
	}
	task.Version = 1
	row, err := encode(key{openTaskPK, task.TaskID}, &task, 1)
	if err != nil {
		return err
	}
	cond := new("attribute_not_exists(#pk) OR #ttl <= :now")
	names := map[string]string{"#pk": "PK", "#ttl": "ttl"}
	vals := item{":now": num(s.now().Unix())}
	b := s.batch()
	b.ops = append(b.ops,
		types.TransactWriteItem{Put: &types.Put{
			TableName:                 b.table,
			Item:                      row,
			ConditionExpression:       cond,
			ExpressionAttributeNames:  names,
			ExpressionAttributeValues: vals,
		}},
		types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
			TableName:                 b.table,
			Key:                       key{doneTaskPK, task.TaskID}.item(),
			ConditionExpression:       cond,
			ExpressionAttributeNames:  names,
			ExpressionAttributeValues: vals,
		}},
	)
	return s.commit(ctx, b)
}

func (s *Store) queryTasks(ctx context.Context, pk string) ([]tasks.Task, error) {
	in := buildQueryInput(s.table, query{pk: pk}, "")
	in.ConsistentRead = new(false)
	in.Limit = new(int32(1000))
	now := s.now()
	var out []tasks.Task
	for {
		resp, err := s.client.Query(ctx, in)
		if err != nil {
			return nil, requestError("query", err)
		}
		s.meter.record(resp.ConsumedCapacity, false)
		for _, row := range resp.Items {
			var v tasks.Task
			if err := decode(row, &v); err != nil {
				return nil, err
			}
			if now.Before(v.ExpiresAt) {
				out = append(out, v)
			}
		}
		if len(resp.LastEvaluatedKey) == 0 {
			return out, nil
		}
		in.ExclusiveStartKey = resp.LastEvaluatedKey
	}
}

func (s *Store) ListTasks(ctx context.Context, state tasks.State, limit int) ([]tasks.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pk, err := taskPK(state)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 100 {
		return nil, app.ErrInvalidCursor
	}
	out, err := s.queryTasks(ctx, pk)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b tasks.Task) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) SaveTask(ctx context.Context, task tasks.Task, expected int64) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	pk, err := taskPK(task.State)
	if err != nil {
		return err
	}
	k := key{pk, task.TaskID}
	old, err := lookup[tasks.Task](ctx, s, k)
	if err != nil {
		return err
	}
	if old.Version != expected || expected <= 0 || expected == math.MaxInt64 {
		return app.ErrConflict
	}
	return s.save(ctx, k, &task, expected)
}

func (s *Store) FinishTask(ctx context.Context, task tasks.Task, expected int64) error {
	old, err := lookup[tasks.Task](ctx, s, key{openTaskPK, task.TaskID})
	if err != nil {
		return err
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
	row, err := encode(key{doneTaskPK, task.TaskID}, &old, expected+1)
	if err != nil {
		return err
	}
	b := s.batch()
	b.remove(key{openTaskPK, task.TaskID}, expected)
	b.ops = append(b.ops, types.TransactWriteItem{Put: &types.Put{
		TableName:                 b.table,
		Item:                      row,
		ConditionExpression:       new("attribute_not_exists(#pk) OR #ttl <= :now"),
		ExpressionAttributeNames:  map[string]string{"#pk": "PK", "#ttl": "ttl"},
		ExpressionAttributeValues: item{":now": num(s.now().Unix())},
	}})
	return s.commit(ctx, b)
}

func (s *Store) DeleteTask(ctx context.Context, task tasks.Task, expected int64) error {
	pk, err := taskPK(task.State)
	if err != nil {
		return err
	}
	k := key{pk, task.TaskID}
	old, err := lookup[tasks.Task](ctx, s, k)
	if err != nil {
		return err
	}
	if old.Version != expected || expected <= 0 {
		return app.ErrConflict
	}
	b := s.batch()
	b.remove(k, expected)
	return s.commit(ctx, b)
}
