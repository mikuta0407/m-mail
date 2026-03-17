package api

import (
	"context"
	"io/fs"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/csrf"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	apimiddleware "github.com/mikuta0407/m-mail/internal/api/middleware"
	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type RouterDeps struct {
	DB       *db.DB
	Sessions *auth.SessionStore
	// CSRF key (32 bytes); reuses SessionAuthKey[:32]
	CSRFKey []byte
	Secure  bool
	// Embedded frontend filesystem (dist/)
	FrontendFS fs.FS
}

func NewRouter(deps RouterDeps) http.Handler {
	r := chi.NewRouter()

	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)

	// gorilla/csrf requires PlaintextHTTPContextKey when running over plain HTTP.
	// Must be added BEFORE the CSRF middleware so the context key is set when
	// CSRF runs its origin/referer checks.
	if !deps.Secure {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := context.WithValue(r.Context(), csrf.PlaintextHTTPContextKey, true)
				next.ServeHTTP(w, r.WithContext(ctx))
			})
		})
	}

	// CSRF protection (exempts GET/HEAD/OPTIONS automatically)
	csrfOpts := []csrf.Option{
		csrf.RequestHeader("X-CSRF-Token"),
		csrf.CookieName("_csrf"),
		csrf.SameSite(csrf.SameSiteLaxMode),
		csrf.Secure(deps.Secure),
	}
	r.Use(csrf.Protect(deps.CSRFKey, csrfOpts...))

	authH := handler.NewAuthHandler(deps.DB, deps.Sessions)
	loginLimiter := apimiddleware.NewRateLimiter(10, time.Minute)
	requireAuth := apimiddleware.RequireAuth(deps.Sessions)

	// Public API routes
	r.Route("/api", func(r chi.Router) {
		r.With(loginLimiter.Limit).Post("/login", authH.Login)
		r.With(loginLimiter.Limit).Post("/register", authH.Register) // TODO: remove before production
		r.Get("/csrf-token", handler.CSRFToken)

		// Authenticated routes
		r.Group(func(r chi.Router) {
			r.Use(requireAuth)
			r.Post("/logout", authH.Logout)
			r.Get("/me", authH.Me)

			// Stubs for subsequent tasks (returns 501)
			r.Get("/accounts", stub501)
			r.Post("/accounts", stub501)
			r.Delete("/accounts/{accountID}", stub501)
		})
	})

	// Serve embedded SPA — must be last
	r.Handle("/*", spaHandler(http.FS(deps.FrontendFS)))

	return r
}

func spaHandler(fsys http.FileSystem) http.Handler {
	fileServer := http.FileServer(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := fsys.Open(r.URL.Path)
		if err != nil {
			r.URL.Path = "/"
		} else {
			f.Close()
		}
		fileServer.ServeHTTP(w, r)
	})
}

func stub501(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotImplemented)
	w.Write([]byte(`{"error":"not implemented","code":"NOT_IMPLEMENTED"}`))
}
