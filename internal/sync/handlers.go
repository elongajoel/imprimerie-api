package sync

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"imprimerie-api/internal/auth"
	"imprimerie-api/internal/httpx"
)

type Handler struct {
	svc *Service
}

func RegisterRoutes(mux *http.ServeMux, svc *Service, authSvc *auth.Service) {
	h := &Handler{svc: svc}
	authed := auth.RequireAuth(authSvc)
	adminOnly := auth.RequireRole(auth.RoleAdmin)

	mux.Handle("POST /api/v1/sync/push", authed(http.HandlerFunc(h.push)))
	mux.Handle("GET /api/v1/sync/pull", authed(http.HandlerFunc(h.pull)))
	mux.Handle("GET /api/v1/sync/conflicts", authed(adminOnly(http.HandlerFunc(h.listConflicts))))
	mux.Handle("POST /api/v1/sync/conflicts/{id}/resolve", authed(adminOnly(http.HandlerFunc(h.resolveConflict))))
}

func (h *Handler) push(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.FromContext(r.Context())
	if !ok || p.Device == nil {
		httpx.WriteError(w, http.StatusBadRequest, "device_required", ErrDeviceRequired.Error())
		return
	}

	var req PushRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	res, err := h.svc.Push(r.Context(), p.Device.ID, p.User.ID, req.Operations)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) pull(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.FromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentification requise")
		return
	}

	since := time.Time{}
	if v := r.URL.Query().Get("since"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error",
				"since doit être une date RFC3339")
			return
		}
		since = parsed
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	res, err := h.svc.Pull(r.Context(), since.UTC(), p.User.ID, limit)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func writeSyncError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidPush), errors.Is(err, ErrConflictValidation):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", err.Error())
	case errors.Is(err, ErrConflictNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrConflictHandled):
		httpx.WriteError(w, http.StatusConflict, "already_handled", err.Error())
	case errors.Is(err, ErrDeviceRequired):
		httpx.WriteError(w, http.StatusBadRequest, "device_required", err.Error())
	default:
		log.Printf("erreur interne sync: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}

func (h *Handler) listConflicts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListConflicts(r.Context(), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"conflicts": list})
}

func (h *Handler) resolveConflict(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrConflictNotFound.Error())
		return
	}
	p, ok := auth.FromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentification requise")
		return
	}

	var req ResolveConflictInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	c, err := h.svc.ResolveConflict(r.Context(), id, p.User.ID, req)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
}
