package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

type bucket struct {
	count     int
	windowEnd time.Time
}

// RateLimiter is a fixed-window rate limiter per key (client IP or another
// identifier such as a login email).
type RateLimiter struct {
	mu      sync.Mutex
	clients map[string]*bucket
	limit   int
	window  time.Duration
	ticker  *time.Ticker
	done    chan struct{}
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	rl := &RateLimiter{
		clients: make(map[string]*bucket),
		limit:   limit,
		window:  window,
		ticker:  time.NewTicker(5 * time.Minute),
		done:    make(chan struct{}),
	}
	// Periodic cleanup to avoid unbounded map growth.
	go func() {
		for {
			select {
			case <-rl.ticker.C:
				rl.mu.Lock()
				now := time.Now()
				for ip, b := range rl.clients {
					if now.After(b.windowEnd) {
						delete(rl.clients, ip)
					}
				}
				rl.mu.Unlock()
			case <-rl.done:
				return
			}
		}
	}()
	return rl
}

// Stop terminates the background cleanup goroutine.
func (rl *RateLimiter) Stop() {
	rl.ticker.Stop()
	close(rl.done)
}

// Blocked reports whether key has used up its budget for the current window,
// without counting an attempt.
func (rl *RateLimiter) Blocked(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.clients[key]
	return ok && time.Now().Before(b.windowEnd) && b.count >= rl.limit
}

// Allow counts an attempt for key and reports whether it is within budget.
func (rl *RateLimiter) Allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	b, ok := rl.clients[ip]
	if !ok || now.After(b.windowEnd) {
		rl.clients[ip] = &bucket{count: 1, windowEnd: now.Add(rl.window)}
		return true
	}
	if b.count >= rl.limit {
		return false
	}
	b.count++
	return true
}

// Limit returns a middleware that applies this rate limiter.
func (rl *RateLimiter) Limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// r.RemoteAddr is the real client IP (rewritten by RealIP only for trusted proxies).
		// Strip the port so that connections from the same IP share one bucket.
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			// Fallback: use RemoteAddr as-is (should not happen in normal operation)
			ip = r.RemoteAddr
		}
		if !rl.Allow(clientKey(ip)) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"error":"too many requests","code":"RATE_LIMITED"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientKey returns the rate-limit key for a client IP. IPv6 clients are
// grouped by /64: a single host typically controls a whole /64 and could
// otherwise switch addresses to get a fresh budget for every request.
func clientKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}
