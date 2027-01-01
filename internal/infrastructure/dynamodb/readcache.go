package dynamodb

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type readCacheKey struct{}

type readCache struct {
	mu   sync.Mutex
	rows map[key]item
}

func WithReadCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, readCacheKey{}, &readCache{rows: map[key]item{}})
}

func cacheFrom(ctx context.Context) *readCache {
	c, _ := ctx.Value(readCacheKey{}).(*readCache)
	return c
}

func accounting(k key) bool {
	return k == governorKey() || k.pk == "QUOTA" || strings.HasPrefix(k.pk, "LEDGER#")
}

func (c *readCache) load(k key) (item, bool) {
	if c == nil || !accounting(k) {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	row, ok := c.rows[k]
	return maps.Clone(row), ok
}

func (c *readCache) store(k key, row item) {
	if c == nil || !accounting(k) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rows[k] = maps.Clone(row)
}

func (c *readCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.rows)
}

func (c *readCache) written(ops []types.TransactWriteItem) {
	for _, op := range ops {
		switch {
		case op.Put != nil:
			c.store(key{stringAttr(op.Put.Item, "PK"), stringAttr(op.Put.Item, "SK")}, op.Put.Item)
		case op.Delete != nil:
			c.store(key{stringAttr(op.Delete.Key, "PK"), stringAttr(op.Delete.Key, "SK")}, nil)
		}
	}
}

func FreshReads(ctx context.Context) context.Context {
	cacheFrom(ctx).clear()
	return ctx
}
