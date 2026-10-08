package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// AdminHandler serves instance-wide settings. Routes must be protected by
// RequireAuth + RequireAdmin.
type AdminHandler struct {
	db           *db.DB
	registration *Registration
	// DefaultAppName is the app name when no admin set one (APP_NAME).
	DefaultAppName string
}

func NewAdminHandler(database *db.DB, registration *Registration) *AdminHandler {
	return &AdminHandler{db: database, registration: registration}
}

type adminSettingsResponse struct {
	RegistrationEnabled bool `json:"registration_enabled"`
	// RegistrationLocked is true when ALLOW_REGISTRATION pins the value.
	RegistrationLocked bool `json:"registration_locked"`
	// AppName is the name shown in the UI; AppNameDefault the one used
	// when it is reset (APP_NAME, else "m-mail").
	AppName        string `json:"app_name"`
	AppNameDefault string `json:"app_name_default"`
}

func (h *AdminHandler) settings(r *http.Request) (adminSettingsResponse, error) {
	enabled, err := h.registration.AllowsAdditionalUsers(r.Context())
	return adminSettingsResponse{
		RegistrationEnabled: enabled,
		RegistrationLocked:  h.registration.LockedByEnv(),
		AppName:             h.db.AppName(r.Context(), h.DefaultAppName),
		AppNameDefault:      h.DefaultAppName,
	}, err
}

// GET /api/admin/settings
func (h *AdminHandler) SettingsGet(w http.ResponseWriter, r *http.Request) {
	resp, err := h.settings(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// PUT /api/admin/settings
func (h *AdminHandler) SettingsUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegistrationEnabled *bool `json:"registration_enabled"`
		// AppName "" resets the name to the default.
		AppName *string `json:"app_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if req.RegistrationEnabled != nil {
		if h.registration.LockedByEnv() {
			writeError(w, http.StatusConflict,
				"registration is fixed by the ALLOW_REGISTRATION environment variable", "LOCKED_BY_ENV")
			return
		}
		if err := h.db.SetAppSetting(r.Context(), db.SettingRegistrationEnabled,
			strconv.FormatBool(*req.RegistrationEnabled)); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}
	if req.AppName != nil {
		name := strings.TrimSpace(*req.AppName)
		if utf8.RuneCountInString(name) > db.MaxAppNameLength {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("app_name must be %d characters or fewer", db.MaxAppNameLength), "BAD_REQUEST")
			return
		}
		if strings.IndexFunc(name, unicode.IsControl) >= 0 {
			writeError(w, http.StatusBadRequest, "app_name must not contain control characters", "BAD_REQUEST")
			return
		}
		if name == h.DefaultAppName {
			name = ""
		}
		if err := h.db.SetAppSetting(r.Context(), db.SettingAppName, name); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}
	h.SettingsGet(w, r)
}
