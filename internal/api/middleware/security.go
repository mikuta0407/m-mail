package middleware

import "net/http"

// SecurityHeaders adds defensive HTTP headers to every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Prevent MIME-type sniffing
		h.Set("X-Content-Type-Options", "nosniff")
		// Disallow this app from being embedded in iframes
		h.Set("X-Frame-Options", "DENY")
		// Minimal referrer leakage
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// Restrict browser features
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}
