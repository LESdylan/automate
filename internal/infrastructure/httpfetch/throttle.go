package httpfetch

import (
	"context"
	"fmt"
	"math"
	"time"
)

const tokenEpsilon = 1e-9

type tokenBucket struct {
	tokens float64
	last   time.Time
}

func (b *tokenBucket) refill(now time.Time, rate, burst float64) {
	if !now.After(b.last) {
		return
	}
	b.tokens += now.Sub(b.last).Seconds() * rate
	if b.tokens > burst {
		b.tokens = burst
	}
	b.last = now
}

func (c *Client) bucket(host string) *tokenBucket {
	b, ok := c.buckets[host]
	if !ok {
		b = &tokenBucket{tokens: float64(c.cfg.PerHostBurst), last: c.clock()}
		c.buckets[host] = b
	}
	return b
}

func (c *Client) waitToken(ctx context.Context, host string) error {
	rate := c.cfg.PerHostRate
	burst := float64(c.cfg.PerHostBurst)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		b := c.bucket(host)
		b.refill(c.clock(), rate, burst)
		if b.tokens+tokenEpsilon >= 1 {
			b.tokens--
			c.mu.Unlock()
			return nil
		}
		wait := time.Duration(math.Ceil((1 - b.tokens) / rate * float64(time.Second)))
		if wait <= 0 {
			wait = time.Nanosecond
		}
		last := b.last
		c.mu.Unlock()

		if err := c.sleep(ctx, wait); err != nil {
			return err
		}

		c.mu.Lock()
		b = c.bucket(host)
		now := c.clock()
		if credited := last.Add(wait); now.Before(credited) {
			now = credited
		}
		b.refill(now, rate, burst)
		c.mu.Unlock()
	}
}

func (c *Client) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) release() {
	<-c.sem
}

func (c *Client) setCooldown(host string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if until.After(c.cooldowns[host]) {
		c.cooldowns[host] = until
	}
}

func (c *Client) cooldownRemaining(host string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.cooldowns[host]
	if !ok {
		return 0
	}
	remaining := until.Sub(c.clock())
	if remaining <= 0 {
		delete(c.cooldowns, host)
		return 0
	}
	return remaining
}

func (c *Client) cooldownError(host string) (Error, bool) {
	remaining := c.cooldownRemaining(host)
	if remaining <= 0 {
		return Error{}, false
	}
	return Error{
		Kind:       RateLimited,
		RetryAfter: remaining,
		Err:        fmt.Errorf("host %s is cooling down", host),
	}, true
}

func (c *Client) HostCooldown(host string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldowns[hostKey(host)]
}
