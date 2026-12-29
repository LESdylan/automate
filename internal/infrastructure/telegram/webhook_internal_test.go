package telegram

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSecretEqual(t *testing.T) {
	for _, tc := range []struct {
		got, want string
		equal     bool
	}{
		{"secret", "secret", true},
		{"secreT", "secret", false},
		{"secret1", "secret", false},
		{"secre", "secret", false},
		{"", "secret", false},
		{strings.Repeat("a", 256), strings.Repeat("a", 256), true},
	} {
		if secretEqual(tc.got, tc.want) != tc.equal {
			t.Errorf("secretEqual(%q, %q) != %v", tc.got, tc.want, tc.equal)
		}
	}
}

func TestFailureLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newFailureLimiter(func() time.Time { return now })
	for range failuresPerWindow {
		if l.exceeded("a") {
			t.Fatal("limited too early")
		}
	}
	if !l.exceeded("a") || l.exceeded("b") {
		t.Fatal("the limit is not per address")
	}
	now = now.Add(failureWindow)
	if l.exceeded("a") {
		t.Fatal("the window did not reset")
	}
	for i := range 3 * maxTrackedAddresses {
		l.exceeded(fmt.Sprint(i))
	}
	if len(l.counts) > maxTrackedAddresses {
		t.Fatalf("tracking %d addresses", len(l.counts))
	}
}
