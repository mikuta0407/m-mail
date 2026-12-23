package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/netip"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/csrf"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	apimiddleware "github.com/mikuta0407/m-mail/internal/api/middleware"
	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/searchindex"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type RouterDeps struct {
	DB          *db.DB
	Sessions    *auth.SessionStore
	Crypto      *auth.Crypto
	Broker      *notify.Broker
	Manager     *imappkg.AccountManager
	CSRFKey     []byte
	Secure      bool
	FrontendFS  fs.FS
	AppName     string
	AccentColor string
	// AllowRegistration is the ALLOW_REGISTRATION override (nil = admin-controlled).
	AllowRegistration *bool
	// TrustedProxies whose forwarding headers are trusted for the client IP.
	TrustedProxies []netip.Prefix
	// TrustedOrigins (host[:port]) accepted by the CSRF origin check in
	// addition to the request's own host.
	TrustedOrigins []string
	// MaxAccounts limits the mail accounts per user (0 = unlimited).
	MaxAccounts int
	// SearchIndex is the optional search index (nil = search with IMAP only).
	SearchIndex *searchindex.Client
}

// NewRouter builds the HTTP router and returns the handler plus a cleanup
// function that must be called on shutdown to stop background goroutines.
func NewRouter(deps RouterDeps) (http.Handler, func()) {
	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID)
	r.Use(apimiddleware.RealIP(deps.TrustedProxies))
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(apimiddleware.SecurityHeaders)
	r.Use(apimiddleware.LimitRequestBody(apimiddleware.MaxRequestBodyBytes))

	// gorilla/csrf requires PlaintextHTTPContextKey before CSRF middleware
	// when running over plain HTTP (dev). Must be first.
	if !deps.Secure {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := context.WithValue(r.Context(), csrf.PlaintextHTTPContextKey, true)
				next.ServeHTTP(w, r.WithContext(ctx))
			})
		})
	}

	r.Use(apimiddleware.DedupeCookie(csrfCookieName, deps.Secure))
	r.Use(csrfProtect(deps))

	registration := handler.NewRegistration(deps.DB, deps.AllowRegistration)
	authH := handler.NewAuthHandler(deps.DB, deps.Sessions, registration)
	// Revoked sessions must not keep an open event stream.
	authH.OnLogout = deps.Broker.DisconnectUser
	adminH := handler.NewAdminHandler(deps.DB, registration)
	adminH.DefaultAppName = deps.AppName
	accountH := handler.NewAccountHandler(deps.DB, deps.Sessions, deps.Crypto, deps.Manager)
	accountH.MaxAccounts = deps.MaxAccounts
	mailboxH := handler.NewMailboxHandler(deps.DB, deps.Sessions, deps.Manager)
	messageH := handler.NewMessageHandler(deps.DB, deps.Sessions, deps.Manager, deps.Broker)
	sendH := handler.NewSendHandler(deps.DB, deps.Sessions, deps.Manager)
	settingsH := handler.NewSettingsHandler(deps.DB, deps.Sessions, deps.Manager)
	sigH := handler.NewSignatureHandler(deps.DB, deps.Sessions)
	filterH := handler.NewFilterHandler(deps.DB, deps.Sessions, deps.Manager)
	searchH := handler.NewSearchHandler(deps.DB, deps.Sessions, deps.Manager)
	searchH.Index = deps.SearchIndex
	sendH.Index = deps.SearchIndex
	loginLimiter := apimiddleware.NewRateLimiter(10, time.Minute)
	// Failed logins per email address, whatever IPs they come from.
	loginFailureLimiter := apimiddleware.NewRateLimiter(20, 15*time.Minute)
	authH.LoginFailures = loginFailureLimiter
	// Endpoints that dial a user-supplied IMAP server (connection test,
	// account create/update): limit probing and credential guessing.
	connTestLimiter := apimiddleware.NewRateLimiter(10, time.Minute)
	cleanup := func() {
		loginLimiter.Stop()
		loginFailureLimiter.Stop()
		connTestLimiter.Stop()
	}
	requireAuth := apimiddleware.RequireAuth(deps.Sessions, func(r *http.Request, userID string) (int64, error) {
		return deps.DB.GetSessionGeneration(r.Context(), userID)
	})
	requireAdmin := apimiddleware.RequireAdmin(deps.Sessions, func(r *http.Request, userID string) (bool, error) {
		user, err := deps.DB.GetUserByID(r.Context(), userID)
		return user.IsAdmin, err
	})

	r.Route("/api", func(r chi.Router) {
		// Public
		r.Get("/csrf-token", handler.CSRFToken)
		r.Get("/config", appConfigHandler(deps.DB, deps.AppName, deps.AccentColor, deps.MaxAccounts))
		r.With(loginLimiter.Limit).Post("/login", authH.Login)
		r.Get("/registration", authH.RegistrationStatus)
		r.With(loginLimiter.Limit).Post("/register", authH.Register)

		// Authenticated
		r.Group(func(r chi.Router) {
			r.Use(requireAuth)

			r.Post("/logout", authH.Logout)
			r.Get("/me", authH.Me)

			// Accounts
			r.With(connTestLimiter.Limit).Post("/accounts/test-connection", accountH.TestConnection)
			r.Get("/accounts", accountH.List)
			r.With(connTestLimiter.Limit).Post("/accounts", accountH.Create)
			r.With(connTestLimiter.Limit).Put("/accounts/{accountID}", accountH.Update)
			r.Delete("/accounts/{accountID}", accountH.Delete)

			// Mailboxes
			r.Get("/accounts/{accountID}/mailboxes", mailboxH.List)
			r.Post("/accounts/{accountID}/mailboxes/refresh-unread", mailboxH.RefreshUnread)

			// Messages
			r.Get("/mailboxes/{mailboxID}/messages", messageH.List)
			r.Get("/mailboxes/{mailboxID}/messages/{uid}", messageH.Get)
			r.Patch("/mailboxes/{mailboxID}/messages/{uid}/flags", messageH.FlagsUpdate)
			r.Post("/mailboxes/{mailboxID}/messages/{uid}/move", messageH.Move)
			r.Delete("/mailboxes/{mailboxID}/messages/{uid}", messageH.Delete)
			r.Get("/mailboxes/{mailboxID}/messages/{uid}/attachments/{partID}", messageH.AttachmentGet)
			r.Get("/mailboxes/{mailboxID}/messages/{uid}/inline/{cid}", messageH.InlineGet)
			r.Get("/mailboxes/{mailboxID}/messages/{uid}/raw", messageH.RawGet)
			r.Post("/mailboxes/{mailboxID}/sync", messageH.Sync)
			r.Post("/mailboxes/{mailboxID}/mark-all-read", messageH.MarkAllRead)

			// Send & Drafts
			r.Post("/send", sendH.SendMessage)
			r.Post("/redirect", sendH.Redirect)
			r.Post("/attachments", sendH.AttachmentUpload)
			r.Post("/attachments/import", sendH.AttachmentImport)
			r.Delete("/attachments/{id}", sendH.AttachmentDelete)
			r.Get("/outbox/{id}", sendH.OutboxGet)
			r.Post("/drafts", sendH.DraftCreate)
			r.Patch("/drafts/{mailboxID}/{uid}", sendH.DraftUpdate)
			r.Delete("/drafts/{mailboxID}/{uid}", sendH.DraftDelete)

			// Settings
			r.Get("/settings/notifications", settingsH.NotificationList)
			r.Put("/settings/notifications/{mailboxID}", settingsH.NotificationUpdate)

			// Signatures
			r.Get("/signatures", sigH.List)
			r.Post("/signatures", sigH.Create)
			r.Put("/signatures/{sigID}", sigH.Update)
			r.Delete("/signatures/{sigID}", sigH.Delete)

			// Filters
			r.Get("/filters", filterH.List)
			r.Post("/filters", filterH.Create)
			r.Put("/filters", filterH.Replace)
			r.Get("/filters/export", filterH.Export)
			r.Post("/filters/import", filterH.Import)
			r.Put("/filters/order", filterH.Reorder)
			r.Post("/filters/run-all", filterH.RunAll)
			r.Put("/filters/{filterID}", filterH.Update)
			r.Delete("/filters/{filterID}", filterH.Delete)
			r.Post("/filters/{filterID}/run", filterH.Run)

			// Search
			r.Get("/search", searchH.Search)
			r.Get("/search/message", searchH.IndexedGet)
			r.Get("/search/message/location", searchH.IndexedLocation)
			r.Get("/search/message/raw", searchH.IndexedRaw)
			r.Get("/search/message/attachments/{partID}", searchH.IndexedAttachment)
			r.Get("/search/message/inline/{cid}", searchH.IndexedInline)

			// SSE
			r.Get("/events", handler.SSEEventsHandler(deps.Sessions, deps.DB, deps.Broker))

			// Admin (instance-wide settings)
			r.Group(func(r chi.Router) {
				r.Use(requireAdmin)
				r.Get("/admin/settings", adminH.SettingsGet)
				r.Put("/admin/settings", adminH.SettingsUpdate)
			})
		})
	})

	// Health check (no auth)
	r.Get("/healthz", healthz(deps.DB))

	// SPA — must be last
	r.Handle("/*", spaHandler(http.FS(deps.FrontendFS)))

	return r, cleanup
}

const csrfCookieName = "_csrf"

// csrfProtect returns the gorilla/csrf middleware.
func csrfProtect(deps RouterDeps) func(http.Handler) http.Handler {
	return csrf.Protect(deps.CSRFKey,
		csrf.RequestHeader("X-CSRF-Token"),
		csrf.CookieName(csrfCookieName),
		// Without an explicit Path the cookie is scoped to the directory of
		// whichever request issued it, and a stale /api/mailboxes/N cookie
		// then shadows the current one for every mutation below it.
		csrf.Path("/"),
		// Match the session lifetime (7 days from its last renewal) rather
		// than gorilla's 12 h default. A cookie that still expires during a
		// long-lived session is re-issued on the next request, and the client
		// retries once with a fresh token.
		csrf.MaxAge(auth.SessionMaxAge),
		csrf.SameSite(csrf.SameSiteLaxMode),
		csrf.Secure(deps.Secure),
		csrf.TrustedOrigins(deps.TrustedOrigins),
		csrf.ErrorHandler(http.HandlerFunc(handler.CSRFFailure)),
	)
}

// appConfigHandler serves the public UI configuration. The app name set by
// an admin (app setting) replaces defaultAppName (APP_NAME).
func appConfigHandler(database *db.DB, defaultAppName, accentColor string, maxAccounts int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(map[string]any{
			"app_name":              database.AppName(r.Context(), defaultAppName),
			"accent_color":          accentColor,
			"max_accounts_per_user": maxAccounts,
		})
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}
}

func healthz(database *db.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := database.Ping(r.Context()); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"status":"error","message":"db unavailable"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	}
}

func spaHandler(fsys http.FileSystem) http.Handler {
	fileServer := http.FileServer(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Binary built without the frontend (only the .gitkeep placeholder
		// is embedded): say so instead of serving a directory listing.
		index, err := fsys.Open("/index.html")
		if err != nil {
			http.Error(w, "frontend not built: run `make build` (or use `make dev-web` for development)",
				http.StatusServiceUnavailable)
			return
		}
		index.Close()

		f, err := fsys.Open(r.URL.Path)
		if err != nil {
			r.URL.Path = "/"
		} else {
			f.Close()
		}
		fileServer.ServeHTTP(w, r)
	})
}
