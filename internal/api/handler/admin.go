package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// AdminHandler serves instance-wide settings. Routes must be protected by
// RequireAuth + RequireAdmin.
type AdminHandler struct {
	db           *db.DB
	registration *Registration
}

func NewAdminHandler(database *db.DB, registration *Registration) *AdminHandler {
	return &AdminHandler{db: database, registration: registration}
}

type adminSettingsResponse struct {
	RegistrationEnabled bool `json:"registration_enabled"`
	// RegistrationLocked is true when ALLOW_REGISTRATION pins the value.
	RegistrationLocked bool `json:"registration_locked"`
}

func (h *AdminHandler) settings(r *http.Request) (adminSettingsResponse, error) {
	enabled, err := h.registration.AllowsAdditionalUsers(r.Context())
	return adminSettingsResponse{
		RegistrationEnabled: enabled,
		RegistrationLocked:  h.registration.LockedByEnv(),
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
	h.SettingsGet(w, r)
}
