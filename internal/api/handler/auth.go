package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gorilla/csrf"
	"golang.org/x/crypto/bcrypt"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type AuthHandler struct {
	db           *db.DB
	sessions     *auth.SessionStore
	registration *Registration
	// OnLogout, if set, is called after a user's sessions were revoked.
	OnLogout func(userID string)
	// LoginFailures, if set, limits failed logins per email address, on
	// top of the per-IP limit (which a distributed guesser can sidestep).
	LoginFailures FailureLimiter
}

// FailureLimiter counts failures per key (see middleware.RateLimiter).
type FailureLimiter interface {
	// Blocked reports whether key has no attempts left.
	Blocked(key string) bool
	// Allow records an attempt for key.
	Allow(key string) bool
}

func NewAuthHandler(database *db.DB, sessions *auth.SessionStore, registration *Registration) *AuthHandler {
	if registration == nil {
		registration = NewRegistration(database, nil)
	}
	return &AuthHandler{db: database, sessions: sessions, registration: registration}
}

const minPasswordLength = 8

// maxPasswordLength is bcrypt's input limit (72 bytes).
const maxPasswordLength = 72

// bcryptCost is the work factor for stored password hashes.
const bcryptCost = 12

// dummyPasswordHash is compared against when the login email is unknown, so
// that response time doesn't reveal whether an account exists.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("m-mail dummy password"), bcryptCost)
	if err != nil {
		panic(err)
	}
	return h
})

// Registration decides whether self-registration is open.
//
//   - The first user can always register (and becomes admin), so a fresh
//     instance can be bootstrapped from the UI.
//   - Otherwise ALLOW_REGISTRATION, when set, decides and cannot be changed
//     from the UI.
//   - Otherwise the admin-controlled app setting decides (default: open).
type Registration struct {
	db       *db.DB
	override *bool
}

func NewRegistration(database *db.DB, override *bool) *Registration {
	return &Registration{db: database, override: override}
}

// LockedByEnv reports whether ALLOW_REGISTRATION pins the setting.
func (p *Registration) LockedByEnv() bool { return p.override != nil }

// AllowsAdditionalUsers reports whether users beyond the first may register.
func (p *Registration) AllowsAdditionalUsers(ctx context.Context) (bool, error) {
	if p.override != nil {
		return *p.override, nil
	}
	v, err := p.db.GetAppSetting(ctx, db.SettingRegistrationEnabled)
	if errors.Is(err, db.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return v == "true", nil
}

// Open reports whether a registration attempt right now would be accepted.
func (p *Registration) Open(ctx context.Context) (bool, error) {
	hasUsers, err := p.db.HasUsers(ctx)
	if err != nil {
		return false, err
	}
	if !hasUsers {
		return true, nil
	}
	return p.AllowsAdditionalUsers(ctx)
}

// POST /api/login
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	// Legacy accounts may differ only in case (migration 00009): look up
	// the address as typed, rate-limit by its canonical form.
	typedEmail := strings.TrimSpace(req.Email)
	req.Email = db.NormalizeEmail(req.Email)
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password required", "BAD_REQUEST")
		return
	}
	if h.LoginFailures != nil && h.LoginFailures.Blocked(req.Email) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts; try again later", "RATE_LIMITED")
		return
	}
	loginFailed := func() {
		if h.LoginFailures != nil {
			h.LoginFailures.Allow(req.Email)
		}
		writeError(w, http.StatusUnauthorized, "invalid credentials", "INVALID_CREDENTIALS")
	}

	user, err := h.db.GetUserByEmail(r.Context(), typedEmail)
	if errors.Is(err, db.ErrNotFound) {
		// Burn the same bcrypt time as a real check (see dummyPasswordHash).
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(req.Password))
		loginFailed()
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		loginFailed()
		return
	}

	if err := h.sessions.SetUserID(w, r, user.ID, user.SessionGeneration); err != nil {
		writeError(w, http.StatusInternalServerError, "session error", "INTERNAL_ERROR")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user": userResponse(user),
	})
}

// POST /api/logout — revokes every session of the user (all devices), not
// just the cookie of this browser.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	if userID != "" {
		if err := h.db.IncrementSessionGeneration(r.Context(), userID); err != nil && !errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if h.OnLogout != nil {
			h.OnLogout(userID)
		}
	}
	if err := h.sessions.Clear(w, r); err != nil {
		writeError(w, http.StatusInternalServerError, "session error", "INTERNAL_ERROR")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/me
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	user, err := h.db.GetUserByID(r.Context(), userID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "UNAUTHORIZED")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, userResponse(user))
}

// GET /api/registration — public; tells the login page whether to offer sign-up.
func (h *AuthHandler) RegistrationStatus(w http.ResponseWriter, r *http.Request) {
	open, err := h.registration.Open(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": open})
}

// POST /api/register creates a new user account.
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	req.Email = db.NormalizeEmail(req.Email)
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password required", "BAD_REQUEST")
		return
	}
	if len(req.Password) < minPasswordLength {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("password must be at least %d characters", minPasswordLength), "BAD_REQUEST")
		return
	}
	if len(req.Password) > maxPasswordLength {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("password must be at most %d bytes", maxPasswordLength), "PASSWORD_TOO_LONG")
		return
	}

	// Check before the (deliberately slow) bcrypt hash so a closed
	// instance can't be used to burn CPU.
	allowAdditional, err := h.registration.AllowsAdditionalUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if !allowAdditional {
		hasUsers, err := h.db.HasUsers(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if hasUsers {
			writeError(w, http.StatusForbidden, "registration is disabled", "REGISTRATION_CLOSED")
			return
		}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcryptCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// The admin may have closed registration while we were hashing.
	if allowAdditional {
		allowAdditional, err = h.registration.AllowsAdditionalUsers(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}

	// RegisterUser re-checks atomically (another bootstrap request may have
	// won the race since the check above).
	user, err := h.db.RegisterUser(r.Context(), req.Email, string(hash), allowAdditional)
	if errors.Is(err, db.ErrRegistrationClosed) {
		writeError(w, http.StatusForbidden, "registration is disabled", "REGISTRATION_CLOSED")
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "email already in use", "EMAIL_TAKEN")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Sign the new user in right away.
	if err := h.sessions.SetUserID(w, r, user.ID, user.SessionGeneration); err != nil {
		writeError(w, http.StatusInternalServerError, "session error", "INTERNAL_ERROR")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"user": userResponse(user),
	})
}

// GET /api/csrf-token — returns the CSRF token for SPA clients
func CSRFToken(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"csrf_token": csrf.Token(r),
	})
}

// CSRFFailure is gorilla/csrf's error handler: it replies in the API's
// JSON error format instead of the default plain-text "Forbidden - ...".
//
// CSRF_INVALID (missing/stale token) is worth one retry with a freshly
// fetched token; CSRF_ORIGIN_INVALID is not (the Origin/Referer did not match
// the request host — typically a reverse proxy rewriting Host without
// TRUSTED_ORIGINS set).
func CSRFFailure(w http.ResponseWriter, r *http.Request) {
	reason := csrf.FailureReason(r)
	switch {
	case errors.Is(reason, csrf.ErrBadOrigin), errors.Is(reason, csrf.ErrBadReferer), errors.Is(reason, csrf.ErrNoReferer):
		writeError(w, http.StatusForbidden,
			"request origin not allowed ("+reason.Error()+"); if this server is behind a reverse proxy, forward the Host header or set TRUSTED_ORIGINS",
			"CSRF_ORIGIN_INVALID")
	case errors.Is(reason, csrf.ErrNoToken), errors.Is(reason, csrf.ErrBadToken):
		writeError(w, http.StatusForbidden, "CSRF token invalid or expired; reload the page", "CSRF_INVALID")
	default:
		// Token generation or cookie encoding failed.
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
	}
}

// --- helpers ---

type userResp struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	IsAdmin bool   `json:"is_admin"`
}

func userResponse(u db.User) userResp {
	return userResp{ID: u.ID, Email: u.Email, IsAdmin: u.IsAdmin}
}
