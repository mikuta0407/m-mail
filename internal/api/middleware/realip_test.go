package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestRealIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	tests := []struct {
		name   string
		remote string
		xff    string
		xrip   string
		want   string
	}{
		{"untrusted peer ignores XFF", "203.0.113.5:1234", "1.2.3.4", "", "203.0.113.5:1234"},
		{"trusted peer uses XFF", "10.0.0.2:1234", "198.51.100.7", "", "198.51.100.7:0"},
		{"spoofed left-most entry ignored", "10.0.0.2:1234", "1.1.1.1, 198.51.100.7", "", "198.51.100.7:0"},
		{"skips chained trusted proxies", "10.0.0.2:1234", "198.51.100.7, 10.0.0.9", "", "198.51.100.7:0"},
		{"trusted peer uses X-Real-IP", "10.0.0.2:1234", "", "198.51.100.8", "198.51.100.8:0"},
		{"garbage XFF keeps peer", "10.0.0.2:1234", "not-an-ip", "", "10.0.0.2:1234"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			h := RealIP(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.RemoteAddr
			}))
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tt.remote
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.xrip != "" {
				req.Header.Set("X-Real-IP", tt.xrip)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if got != tt.want {
				t.Errorf("RemoteAddr = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRealIPNoTrustedProxies(t *testing.T) {
	var got string
	h := RealIP(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.RemoteAddr
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != "203.0.113.5:1234" {
		t.Errorf("RemoteAddr = %q", got)
	}
}
