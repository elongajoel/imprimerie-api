package backup

import (
	"errors"
	"log"
	"net/http"
	"strconv"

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

	mux.Handle("POST /api/v1/backups", authed(adminOnly(http.HandlerFunc(h.create))))
	mux.Handle("GET /api/v1/backups", authed(adminOnly(http.HandlerFunc(h.list))))
	mux.Handle("GET /api/v1/backups/{id}/download", authed(adminOnly(http.HandlerFunc(h.download))))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.FromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentification requise")
		return
	}
	l, err := h.svc.Create(r.Context(), p.User.ID)
	if err != nil {
		log.Printf("erreur sauvegarde: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "backup_failed", "La sauvegarde a échoué")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, l)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.List(r.Context(), limit)
	if err != nil {
		log.Printf("erreur liste sauvegardes: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"backups": list})
}

func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrBackupNotFound.Error())
		return
	}
	path, name, err := h.svc.FilePath(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrBackupNotFound) {
			httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		httpx.WriteError(w, http.StatusConflict, "backup_unavailable", err.Error())
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, path)
}
