package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"
)

func constantTimeEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (a *API) authorized(r *http.Request) bool {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	return constantTimeEqual(header[len(prefix):], a.cfg.Token)
}

type authBucket struct {
	windowStart time.Time
	failures    int
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*authBucket
	order   []string
	limit   int
	window  time.Duration
	cap     int
	clock   func() time.Time
}

func newRateLimiter(limit int, window time.Duration, clock func() time.Time) *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*authBucket), limit: limit, window: window, cap: 1024, clock: clock}
}

func (l *rateLimiter) bucket(address string) *authBucket {
	now := l.clock()
	b, ok := l.buckets[address]
	if !ok {
		b = &authBucket{windowStart: now}
		l.buckets[address] = b
		l.order = append(l.order, address)
		for len(l.order) > l.cap {
			oldest := l.order[0]
			l.order = l.order[1:]
			delete(l.buckets, oldest)
		}
		return b
	}
	if now.Sub(b.windowStart) >= l.window {
		b.windowStart, b.failures = now, 0
	}
	return b
}

func (l *rateLimiter) blocked(address string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bucket(address).failures >= l.limit
}

func (l *rateLimiter) fail(address string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bucket(address).failures++
}
