package middleware

import (
	"net/http"
	"path"
)

// DedupeCookie keeps only one cookie called name on the request and, when
// the browser sent several, expires the extra ones.
//
// Older builds issued the CSRF cookie without a Path, so browsers scoped it
// to the directory of whichever request created it (/api, /api/mailboxes/3,
// ...). Such a cookie is sent before the current Path=/ one (longer paths
// come first) and gorilla/csrf reads only the first, so every mutation
// under that directory failed with "CSRF token invalid" until it expired.
// The Path=/ cookie is the last one (shortest path); the others are deleted
// at every parent directory of the request path, which is where they can
// live if the browser sends them here.
func DedupeCookie(name string, secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookies := r.Cookies()
			n := 0
			for _, c := range cookies {
				if c.Name == name {
					n++
				}
			}
			if n <= 1 {
				next.ServeHTTP(w, r)
				return
			}

			// Rebuild the Cookie header with only the last cookie of that name.
			r = r.Clone(r.Context())
			r.Header.Del("Cookie")
			seen := 0
			for _, c := range cookies {
				if c.Name == name {
					seen++
					if seen < n {
						continue
					}
				}
				r.AddCookie(c)
			}

			for dir := path.Dir(r.URL.Path); dir != "/" && dir != "."; dir = path.Dir(dir) {
				http.SetCookie(w, &http.Cookie{
					Name:     name,
					Value:    "",
					Path:     dir,
					MaxAge:   -1,
					HttpOnly: true,
					Secure:   secure,
					SameSite: http.SameSiteLaxMode,
				})
			}
			next.ServeHTTP(w, r)
		})
	}
}
