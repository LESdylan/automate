package enrichment

import (
	"context"
	"fmt"
	"sync"
)

type Key struct {
	ContentHash    string
	ProfileVersion int64
	Model          string
}

func KeyFor(req Request, model string) Key {
	return Key{ContentHash: req.ContentHash, ProfileVersion: req.ProfileVersion, Model: model}
}

type Store interface {
	Get(ctx context.Context, key Key) (Result, bool, error)
	Put(ctx context.Context, key Key, result Result) error
}

type MemoryStore struct {
	mu      sync.Mutex
	entries map[Key]Result
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{entries: make(map[Key]Result)}
}

func (s *MemoryStore) Get(_ context.Context, key Key) (Result, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, ok := s.entries[key]
	return result, ok, nil
}

func (s *MemoryStore) Put(_ context.Context, key Key, result Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[key] = result
	return nil
}

type Cache struct {
	analyzer Analyzer
	store    Store
	model    string
}

func NewCache(analyzer Analyzer, store Store, model string) *Cache {
	return &Cache{analyzer: analyzer, store: store, model: model}
}

func (c *Cache) Analyze(ctx context.Context, req Request) (Result, error) {
	key := KeyFor(req, c.model)
	cached, ok, err := c.store.Get(ctx, key)
	if err != nil {
		return Result{}, fmt.Errorf("enrichment cache read: %w", err)
	}
	if ok {
		return cached, nil
	}
	result, err := c.analyzer.Analyze(ctx, req)
	if err != nil {
		return Result{}, err
	}
	if err := c.store.Put(ctx, key, result); err != nil {
		return Result{}, fmt.Errorf("enrichment cache write: %w", err)
	}
	return result, nil
}
