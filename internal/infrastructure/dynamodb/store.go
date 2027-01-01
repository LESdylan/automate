package dynamodb

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type API interface {
	GetItem(context.Context, *sdk.GetItemInput, ...func(*sdk.Options)) (*sdk.GetItemOutput, error)
	Query(context.Context, *sdk.QueryInput, ...func(*sdk.Options)) (*sdk.QueryOutput, error)
	PutItem(context.Context, *sdk.PutItemInput, ...func(*sdk.Options)) (*sdk.PutItemOutput, error)
	TransactWriteItems(context.Context, *sdk.TransactWriteItemsInput, ...func(*sdk.Options)) (*sdk.TransactWriteItemsOutput, error)
}

type tableAPI interface {
	CreateTable(context.Context, *sdk.CreateTableInput, ...func(*sdk.Options)) (*sdk.CreateTableOutput, error)
	UpdateTimeToLive(context.Context, *sdk.UpdateTimeToLiveInput, ...func(*sdk.Options)) (*sdk.UpdateTimeToLiveOutput, error)
}

func CreateTable(ctx context.Context, client tableAPI, table string, readUnits, writeUnits int64) error {
	_, err := client.CreateTable(ctx, &sdk.CreateTableInput{
		TableName: &table, BillingMode: types.BillingModeProvisioned,
		ProvisionedThroughput: &types.ProvisionedThroughput{ReadCapacityUnits: &readUnits, WriteCapacityUnits: &writeUnits},
		AttributeDefinitions:  []types.AttributeDefinition{{AttributeName: new("PK"), AttributeType: types.ScalarAttributeTypeS}, {AttributeName: new("SK"), AttributeType: types.ScalarAttributeTypeS}},
		KeySchema:             []types.KeySchemaElement{{AttributeName: new("PK"), KeyType: types.KeyTypeHash}, {AttributeName: new("SK"), KeyType: types.KeyTypeRange}},
	})
	if err != nil {
		return fmt.Errorf("create table: %w", err)
	}
	_, err = client.UpdateTimeToLive(ctx, &sdk.UpdateTimeToLiveInput{TableName: &table, TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: new("ttl"), Enabled: new(true)}})
	if err != nil {
		return fmt.Errorf("enable ttl: %w", err)
	}
	return nil
}

type Capacity struct{ Read, Write float64 }
type Meter struct {
	mu    sync.Mutex
	total Capacity
}

func (m *Meter) Snapshot() Capacity {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.total
}

func (m *Meter) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total = Capacity{}
}

func (m *Meter) record(c *types.ConsumedCapacity, write bool) {
	if c == nil {
		return
	}
	r, w := aws.ToFloat64(c.ReadCapacityUnits), aws.ToFloat64(c.WriteCapacityUnits)
	if c.ReadCapacityUnits == nil && c.WriteCapacityUnits == nil {
		if write {
			w = aws.ToFloat64(c.CapacityUnits)
		} else {
			r = aws.ToFloat64(c.CapacityUnits)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total.Read += r
	m.total.Write += w
}

type Store struct {
	client API
	table  string
	now    func() time.Time
	meter  Meter
}

func New(client API, table string) *Store { return &Store{client: client, table: table, now: time.Now} }

func (s *Store) Meter() *Meter { return &s.meter }

type failure string

func (e failure) Error() string { return string(e) }

const ErrThrottled failure = "dynamodb throttled"
const total = types.ReturnConsumedCapacityTotal

func requestError(op string, err error) error {
	var canceled *types.TransactionCanceledException
	var coded interface{ ErrorCode() string }
	var cause error
	if errors.As(err, &canceled) {
		for _, r := range canceled.CancellationReasons {
			switch aws.ToString(r.Code) {
			case "ConditionalCheckFailed", "TransactionConflict":
				cause = app.ErrConflict
			case "ThrottlingError", "ProvisionedThroughputExceeded":
				cause = ErrThrottled
			}
		}
	} else if errors.As(err, &coded) {
		switch coded.ErrorCode() {
		case "ConditionalCheckFailedException", "TransactionConflictException":
			cause = app.ErrConflict
		case "ProvisionedThroughputExceededException", "ThrottlingException", "RequestLimitExceeded", "Throttling":
			cause = ErrThrottled
		}
	}
	if cause != nil {
		return fmt.Errorf("%s: %w: %w", op, cause, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (s *Store) get(ctx context.Context, k key) (item, error) {
	cache := cacheFrom(ctx)
	if row, ok := cache.load(k); ok {
		return row, nil
	}
	out, err := s.client.GetItem(ctx, &sdk.GetItemInput{TableName: &s.table, Key: k.item(), ConsistentRead: new(true), ReturnConsumedCapacity: total})
	if err != nil {
		return nil, requestError("get item", err)
	}
	s.meter.record(out.ConsumedCapacity, false)
	cache.store(k, out.Item)
	return out.Item, nil
}

func lookup[T any](ctx context.Context, s *Store, k key) (T, error) {
	var v T
	row, err := s.get(ctx, k)
	if err != nil {
		return v, err
	}
	if len(row) == 0 {
		return v, app.ErrNotFound
	}
	err = decode(row, &v)
	return v, err
}

func optional[T any](ctx context.Context, s *Store, k key) (T, error) {
	v, err := lookup[T](ctx, s, k)
	if errors.Is(err, app.ErrNotFound) {
		return v, nil
	}
	return v, err
}

type batch struct {
	table *string
	ops   []types.TransactWriteItem
	err   error
}

func (s *Store) batch() *batch { return &batch{table: &s.table} }

func condition(expected int64) (*string, map[string]string, item) {
	if expected == 0 {
		return new("attribute_not_exists(#pk)"), map[string]string{"#pk": "PK"}, nil
	}
	return new("#v = :v"), map[string]string{"#v": "v"}, item{":v": num(expected)}
}

func (b *batch) put(k key, v any, expected int64) {
	if b.err != nil {
		return
	}
	if expected < 0 || expected == math.MaxInt64 {
		b.err = app.ErrConflict
		return
	}
	row, err := encode(k, v, expected+1)
	if err != nil {
		b.err = err
		return
	}
	b.putItem(row, expected)
	if r, ok := v.(*rg.Reservation); ok && k.pk == "RSV" && r.State == rg.Open {
		b.put(key{"RSV#OPEN", r.ID}, r, expected)
	}
}

func (b *batch) putItem(row item, expected int64) *types.Put {
	cond, names, vals := condition(expected)
	p := &types.Put{TableName: b.table, Item: row, ConditionExpression: cond, ExpressionAttributeNames: names, ExpressionAttributeValues: vals}
	b.ops = append(b.ops, types.TransactWriteItem{Put: p})
	return p
}

func (b *batch) remove(k key, expected int64) {
	if expected <= 0 {
		b.err = app.ErrConflict
		return
	}
	cond, names, vals := condition(expected)
	b.ops = append(b.ops, types.TransactWriteItem{Delete: &types.Delete{TableName: b.table, Key: k.item(), ConditionExpression: cond, ExpressionAttributeNames: names, ExpressionAttributeValues: vals}})
}

func (b *batch) check(k key, expected int64) {
	cond, names, vals := condition(expected)
	b.ops = append(b.ops, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{TableName: b.table, Key: k.item(), ConditionExpression: cond, ExpressionAttributeNames: names, ExpressionAttributeValues: vals}})
}

func (s *Store) transact(ctx context.Context, b *batch) error {
	if b.err != nil {
		return b.err
	}
	out, err := s.client.TransactWriteItems(ctx, &sdk.TransactWriteItemsInput{TransactItems: b.ops, ClientRequestToken: new(rand.Text()), ReturnConsumedCapacity: total})
	if err != nil {
		cacheFrom(ctx).clear()
		return requestError("transaction", err)
	}
	for i := range out.ConsumedCapacity {
		s.meter.record(&out.ConsumedCapacity[i], true)
	}
	cacheFrom(ctx).written(b.ops)
	return nil
}

func (s *Store) commit(ctx context.Context, b *batch) error {
	if b.err != nil {
		return b.err
	}
	if want, ok := app.LeaseFromContext(ctx); ok {
		current, err := s.GetLease(ctx, want.Name)
		if errors.Is(err, app.ErrNotFound) {
			return app.ErrConflict
		}
		if err != nil {
			return err
		}
		if !owns(current, want) || !s.now().Before(current.ValidUntil) {
			return app.ErrConflict
		}
		b.check(leaseKey(want.Name), current.Version)
	}
	return s.transact(ctx, b)
}

func (s *Store) save(ctx context.Context, k key, v any, expected int64) error {
	b := s.batch()
	b.put(k, v, expected)
	if b.err != nil {
		return b.err
	}
	if _, ok := app.LeaseFromContext(ctx); ok || len(b.ops) > 1 {
		return s.commit(ctx, b)
	}
	p := b.ops[0].Put
	out, err := s.client.PutItem(ctx, &sdk.PutItemInput{TableName: p.TableName, Item: p.Item, ConditionExpression: p.ConditionExpression, ExpressionAttributeNames: p.ExpressionAttributeNames, ExpressionAttributeValues: p.ExpressionAttributeValues, ReturnConsumedCapacity: total})
	if err != nil {
		cacheFrom(ctx).clear()
		return requestError("put item", err)
	}
	s.meter.record(out.ConsumedCapacity, true)
	cacheFrom(ctx).written(b.ops)
	return nil
}

func governorError(err error) error {
	if errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("%w: %w", rg.ErrConflict, err)
	}
	return err
}
