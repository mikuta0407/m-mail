package middleware

import "net/http"

// MaxRequestBodyBytes caps every request body. All API requests are small
// JSON documents; the limit only needs headroom for large message bodies.
const MaxRequestBodyBytes = 25 << 20 // 25 MiB

// LimitRequestBody wraps the request body in http.MaxBytesReader so handlers
// reading it fail once more than limit bytes have been consumed.
func LimitRequestBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
