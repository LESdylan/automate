package enrichment

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/matching"
)

type countingAnalyzer struct {
	calls  int
	result Result
	err    error
}

func (a *countingAnalyzer) Analyze(_ context.Context, _ Request) (Result, error) {
	a.calls++
	return a.result, a.err
}

type failingStore struct {
	readErr  error
	writeErr error
}

func (s failingStore) Get(context.Context, Key) (Result, bool, error) {
	return Result{}, false, s.readErr
}

func (s failingStore) Put(context.Context, Key, Result) error { return s.writeErr }

func analysedResult() Result {
	return Result{
		Verdicts:     []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "mid level stated"}},
		Requirements: []string{"go"},
		Confidence:   0.9,
		Model:        "local-test",
		InputHash:    "hash-a",
	}
}

func cacheRequest() Request {
	return Request{JobID: "job-1", ContentHash: "hash-a", ProfileVersion: 4}
}

func TestCacheReusesUnchangedInput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		hash    string
		version int64
		model   string
		calls   int
	}{
		{"unchanged", "hash-a", 4, "local-test", 1},
		{"changed description", "hash-b", 4, "local-test", 2},
		{"changed profile", "hash-a", 5, "local-test", 2},
		{"changed model", "hash-a", 4, "other-model", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			analyzer := &countingAnalyzer{result: analysedResult()}
			first := NewCache(analyzer, store, "local-test")
			second := NewCache(analyzer, store, tc.model)
			req := cacheRequest()
			if _, err := first.Analyze(t.Context(), req); err != nil {
				t.Fatalf("first analyze: %v", err)
			}
			req.ContentHash, req.ProfileVersion = tc.hash, tc.version
			got, err := second.Analyze(t.Context(), req)
			if err != nil {
				t.Fatalf("second analyze: %v", err)
			}
			if analyzer.calls != tc.calls {
				t.Fatalf("analyses = %d, want %d", analyzer.calls, tc.calls)
			}
			if tc.calls == 1 && !reflect.DeepEqual(got, analysedResult()) {
				t.Fatalf("cached result = %+v", got)
			}
		})
	}
}

func TestCacheDoesNotStoreFailures(t *testing.T) {
	store := NewMemoryStore()
	want := errors.New("model unavailable")
	analyzer := &countingAnalyzer{err: want}
	cache := NewCache(analyzer, store, "local-test")
	for range 2 {
		if _, err := cache.Analyze(t.Context(), cacheRequest()); !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
	if analyzer.calls != 2 {
		t.Fatalf("analyses = %d, want 2", analyzer.calls)
	}
}

func TestCacheStoreErrors(t *testing.T) {
	cause := errors.New("store down")
	for _, tc := range []struct {
		name  string
		store Store
	}{
		{"read", failingStore{readErr: cause}},
		{"write", failingStore{writeErr: cause}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			analyzer := &countingAnalyzer{result: analysedResult()}
			cache := NewCache(analyzer, tc.store, "local-test")
			if _, err := cache.Analyze(t.Context(), cacheRequest()); !errors.Is(err, cause) {
				t.Fatalf("error = %v, want wrapped %v", err, cause)
			}
		})
	}
}

func TestCacheKey(t *testing.T) {
	req := cacheRequest()
	key := KeyFor(req, "local-test")
	if key.ContentHash != "hash-a" || key.ProfileVersion != 4 || key.Model != "local-test" {
		t.Fatalf("key = %+v", key)
	}
	if KeyFor(req, "other") == key {
		t.Fatal("model is not part of the key")
	}
}

func TestMemoryStoreConcurrent(t *testing.T) {
	store := NewMemoryStore()
	var group sync.WaitGroup
	for i := range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			key := Key{ContentHash: "hash-a", ProfileVersion: int64(i), Model: "local-test"}
			if err := store.Put(t.Context(), key, analysedResult()); err != nil {
				t.Errorf("put: %v", err)
			}
			if _, ok, err := store.Get(t.Context(), key); err != nil || !ok {
				t.Errorf("get = %t, %v", ok, err)
			}
		}()
	}
	group.Wait()
}

func TestMemoryStoreMiss(t *testing.T) {
	store := NewMemoryStore()
	got, ok, err := store.Get(t.Context(), Key{ContentHash: "absent"})
	if err != nil || ok || !reflect.DeepEqual(got, Result{}) {
		t.Fatalf("get = %+v, %t, %v", got, ok, err)
	}
}
