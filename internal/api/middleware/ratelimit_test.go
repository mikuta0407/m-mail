package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientKeyGroupsIPv6By64(t *testing.T) {
	tests := map[string]string{
		"203.0.113.5":            "203.0.113.5",
		"::ffff:203.0.113.5":     "203.0.113.5",
		"2001:db8:1:2::1":        "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::abc": "2001:db8:1:2::/64",
		"not-an-ip":              "not-an-ip",
	}
	for ip, want := range tests {
		if got := clientKey(ip); got != want {
			t.Errorf("clientKey(%q) = %q, want %q", ip, got, want)
		}
	}
}

func TestLimitSharesBudgetWithinIPv6Prefix(t *testing.T) {
	rl := NewRateLimiter(2, time.Minute)
	defer rl.Stop()
	h := rl.Limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	codes := []int{}
	for _, remote := range []string{"[2001:db8::1]:1", "[2001:db8::2]:1", "[2001:db8::3]:1", "[2001:db9::1]:1"} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	want := []int{200, 200, http.StatusTooManyRequests, 200}
	for i := range want {
		if codes[i] != want[i] {
			t.Fatalf("codes = %v, want %v", codes, want)
		}
	}
}

func TestBlockedDoesNotCount(t *testing.T) {
	rl := NewRateLimiter(1, time.Minute)
	defer rl.Stop()
	if rl.Blocked("k") {
		t.Fatal("fresh key blocked")
	}
	rl.Allow("k")
	if !rl.Blocked("k") {
		t.Fatal("key not blocked after using its budget")
	}
}
