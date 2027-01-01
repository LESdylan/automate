package mock

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type object map[string]any
type failure struct {
	Path       string `json:"path"`
	Status     int    `json:"status"`
	RetryAfter string `json:"retry_after"`
	Oversized  bool   `json:"oversized"`
	Delay      string `json:"delay"`
	wait       time.Duration
}

type server struct {
	mu        sync.Mutex
	boards    map[string]map[string]object
	updates   []update
	sent      []object
	calls     map[string]int
	webhook   string
	failures  map[string][]failure
	published string
}

func New() http.Handler {
	s := &server{boards: make(map[string]map[string]object), sent: []object{}, calls: make(map[string]int), failures: make(map[string][]failure), published: time.Now().UTC().Truncate(time.Hour).Format(time.RFC3339)}
	for _, provider := range []string{"greenhouse", "lever", "ashby"} {
		jobs := map[string]object{}
		for id, title := range map[string]string{"1": "Junior Backend Engineer", "2": "Platform Engineer"} {
			jobs[id] = fixture(provider, "orbit", id, title, s.published)
		}
		s.boards[provider+"/orbit"] = jobs
	}
	mux := http.NewServeMux()
	for pattern, name := range map[string]string{
		"GET /v1/boards/{board}/jobs":        "greenhouse",
		"GET /v1/boards/{board}/jobs/{id}":   "greenhouse",
		"GET /v0/postings/{board}":           "lever",
		"GET /posting-api/job-board/{board}": "ashby",
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.provider(w, r, name) })
	}
	mux.HandleFunc("GET /feeds/{file}", s.feed)
	mux.HandleFunc("POST /api/generate", s.generate)
	mux.HandleFunc("POST /{bot}/{method}", s.telegram)
	mux.HandleFunc("POST /_mock/updates", s.enqueue)
	mux.HandleFunc("GET /_mock/sent", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(r.Context(), w, s.sent)
	})
	mux.HandleFunc("GET /_mock/calls", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(r.Context(), w, s.calls)
	})
	mux.HandleFunc("POST /_mock/failures", s.inject)
	mux.HandleFunc("PUT /_mock/jobs/{provider}/{board}/{id}", s.change)
	mux.HandleFunc("DELETE /_mock/jobs/{provider}/{board}/{id}", s.change)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/_mock/") && s.fail(w, r) {
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func reply(_ context.Context, w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func read(ctx context.Context, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	return ctx.Err() == nil && d.Decode(v) == nil && errors.Is(d.Decode(new(any)), io.EOF)
}

func (s *server) inject(w http.ResponseWriter, r *http.Request) {
	var f failure
	if !read(r.Context(), r, &f) || !strings.HasPrefix(f.Path, "/") || f.Status != 0 && (f.Status < 200 || f.Status > 599) || strings.ContainsAny(f.RetryAfter, "\r\n") {
		w.WriteHeader(400)
		return
	}
	if f.Delay != "" {
		var err error
		f.wait, err = time.ParseDuration(f.Delay)
		if err != nil || f.wait < 0 {
			w.WriteHeader(400)
			return
		}
	}
	s.mu.Lock()
	s.failures[f.Path] = append(s.failures[f.Path], f)
	s.mu.Unlock()
	reply(r.Context(), w, true)
}

func (s *server) fail(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	q := s.failures[r.URL.Path]
	if len(q) == 0 {
		s.mu.Unlock()
		return false
	}
	f := q[0]
	if len(q) == 1 {
		delete(s.failures, r.URL.Path)
	} else {
		s.failures[r.URL.Path] = q[1:]
	}
	s.mu.Unlock()
	if f.wait > 0 {
		select {
		case <-time.After(f.wait):
		case <-r.Context().Done():
			return true
		}
	}
	if f.RetryAfter != "" {
		w.Header().Set("Retry-After", f.RetryAfter)
	}
	if f.Status != 0 {
		w.WriteHeader(f.Status)
	}
	if f.Oversized {
		block := strings.Repeat("x", 1<<16)
		for range 128 {
			if _, err := io.WriteString(w, block); err != nil {
				return true
			}
		}
		_, _ = io.WriteString(w, "x")
		return true
	}
	return f.Status != 0
}
