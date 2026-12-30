package dynamodb

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

type query struct{ pk, prefix, after, before string }

func (q query) cursor(table, sk string) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%q/%q/%q/%q/%q/%q", table, q.pk, q.prefix, q.after, q.before, sk))
	return base64.RawURLEncoding.EncodeToString(append(digest[:], sk...))
}

func (q query) resume(table, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(data) <= sha256.Size {
		return "", app.ErrInvalidCursor
	}
	sk := string(data[sha256.Size:])
	if !utf8.ValidString(sk) || !strings.HasPrefix(sk, q.prefix) || sk <= q.after || q.before != "" && sk >= q.before || token != q.cursor(table, sk) {
		return "", app.ErrInvalidCursor
	}
	return sk, nil
}

func buildQueryInput(table string, q query, start string) *sdk.QueryInput {
	names := map[string]string{"#p": "PK"}
	vals := item{":p": str(q.pk)}
	expr := "#p = :p"
	switch {
	case q.prefix != "":
		expr += " AND begins_with(#s, :s)"
		vals[":s"] = str(q.prefix)
	case q.after != "":
		expr += " AND #s > :s"
		vals[":s"] = str(q.after)
	case q.before != "":
		expr += " AND #s < :s"
		vals[":s"] = str(q.before)
	}
	if vals[":s"] != nil {
		names["#s"] = "SK"
	}
	in := &sdk.QueryInput{TableName: &table, KeyConditionExpression: &expr, ExpressionAttributeNames: names, ExpressionAttributeValues: vals, ConsistentRead: new(true), ReturnConsumedCapacity: total}
	if start != "" {
		in.ExclusiveStartKey = key{q.pk, start}.item()
	}
	return in
}

func (s *Store) page(ctx context.Context, q query, limit int, cursor string) ([]item, string, error) {
	if limit <= 0 {
		return nil, "", app.ErrInvalidCursor
	}
	start, err := q.resume(s.table, cursor)
	if err != nil {
		return nil, "", err
	}
	in := buildQueryInput(s.table, q, start)
	var rows []item
	for len(rows) < limit {
		remaining := limit - len(rows)
		if remaining <= 0 || remaining > math.MaxInt32 {
			return nil, "", app.ErrInvalidCursor
		}
		in.Limit = new(int32(remaining))
		out, err := s.client.Query(ctx, in)
		if err != nil {
			return nil, "", requestError("query", err)
		}
		s.meter.record(out.ConsumedCapacity, false)
		rows = append(rows, out.Items...)
		if len(out.LastEvaluatedKey) == 0 {
			return rows, "", nil
		}
		last := stringAttr(out.LastEvaluatedKey, "SK")
		if stringAttr(out.LastEvaluatedKey, "PK") != q.pk || last <= start {
			return nil, "", fmt.Errorf("invalid last evaluated key for %q", q.pk)
		}
		start = last
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	return rows, q.cursor(s.table, start), nil
}

func list[T any](ctx context.Context, s *Store, q query, limit int, cursor string) (app.Page[T], error) {
	var p app.Page[T]
	rows, next, err := s.page(ctx, q, limit, cursor)
	if err != nil {
		return p, err
	}
	p.Cursor = next
	now := s.now()
	for _, row := range rows {
		var v T
		if err := decode(row, &v); err != nil {
			return app.Page[T]{}, err
		}
		if expiry := expires(&v); expiry == nil || now.Before(*expiry) {
			p.Items = append(p.Items, v)
		}
	}
	return p, nil
}
