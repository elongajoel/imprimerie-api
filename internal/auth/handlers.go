package auth

import (
	"errors"
	"net/http"
	"strings"

	"imprimerie-api/internal/httpx"
)

type Handler struct {
	svc *Service
}

// RegisterRoutes déclare toutes les routes d'authentification, d'utilisateurs et d'appareils.
func RegisterRoutes(mux *http.ServeMux, svc *Service) {
	h := &Handler{svc: svc}

	authed := RequireAuth(svc)
	adminOnly := RequireRole(RoleAdmin)

	mux.HandleFunc("POST /api/v1/auth/login", h.login)

	mux.Handle("POST /api/v1/auth/logout", authed(http.HandlerFunc(h.logout)))
	mux.Handle("GET /api/v1/auth/me", authed(http.HandlerFunc(h.me)))

	mux.Handle("GET /api/v1/users", authed(adminOnly(http.HandlerFunc(h.listUsers))))
	mux.Handle("POST /api/v1/users", authed(adminOnly(http.HandlerFunc(h.createUser))))
	mux.Handle("PATCH /api/v1/users/{id}", authed(adminOnly(http.HandlerFunc(h.updateUser))))

	mux.Handle("GET /api/v1/devices", authed(adminOnly(http.HandlerFunc(h.listDevices))))
	mux.Handle("PATCH /api/v1/devices/{id}", authed(adminOnly(http.HandlerFunc(h.updateDevice))))
}

type loginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name"`
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	result, err := h.svc.Login(r.Context(), req.Username, req.Password, req.DeviceName)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Logout(r.Context(), BearerToken(r)); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Impossible de fermer la session")
		return
	}
	httpx.WriteJSON(w, http.StatusNoContent, nil)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	principal, ok := FromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "Authentification requise")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, principal)
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.svc.ListUsers(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Impossible de lister les utilisateurs")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var req CreateUserInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	user, err := h.svc.CreateUser(r.Context(), req)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, user)
}

func (h *Handler) updateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}

	var req UpdateUserInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := FromContext(r.Context())
	if principal.User.ID == id {
		if (req.IsActive != nil && !*req.IsActive) || (req.Role != nil && *req.Role != RoleAdmin) {
			httpx.WriteError(w, http.StatusConflict, "self_lockout", "Vous ne pouvez pas désactiver ou rétrograder votre propre compte")
			return
		}
	}

	user, err := h.svc.UpdateUser(r.Context(), id, req)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, user)
}

func (h *Handler) listDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := h.svc.ListDevices(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Impossible de lister les appareils")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

type deviceUpdateRequest struct {
	IsAuthorized *bool `json:"is_authorized"`
}

func (h *Handler) updateDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}

	var req deviceUpdateRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if req.IsAuthorized == nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", "le champ is_authorized est obligatoire")
		return
	}

	device, err := h.svc.SetDeviceAuthorized(r.Context(), id, *req.IsAuthorized)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, device)
}

func writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", err.Error())
	case errors.Is(err, ErrUserInactive), errors.Is(err, ErrDeviceUnauthorized):
		httpx.WriteError(w, http.StatusForbidden, "account_blocked", err.Error())
	case errors.Is(err, ErrSessionExpired), errors.Is(err, ErrInvalidToken):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_token", err.Error())
	case errors.Is(err, ErrUsernameTaken):
		httpx.WriteError(w, http.StatusConflict, "username_taken", err.Error())
	case errors.Is(err, ErrEmailTaken):
		httpx.WriteError(w, http.StatusConflict, "email_taken", err.Error())
	case errors.Is(err, ErrLastAdmin):
		httpx.WriteError(w, http.StatusConflict, "last_admin", err.Error())
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrInvalidRole):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
