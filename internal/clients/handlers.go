package clients

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"imprimerie-api/internal/auth"
	"imprimerie-api/internal/httpx"
)

type Handler struct {
	svc *Service
}

func RegisterRoutes(mux *http.ServeMux, svc *Service, authSvc *auth.Service) {
	h := &Handler{svc: svc}
	authed := auth.RequireAuth(authSvc)

	mux.Handle("GET /api/v1/clients", authed(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/clients", authed(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/clients/{id}", authed(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/clients/{id}", authed(http.HandlerFunc(h.update)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	search := r.URL.Query().Get("search")

	list, err := h.svc.List(r.Context(), search, limit)
	if err != nil {
		writeClientError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"clients": list})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req CreateClientInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	client, err := h.svc.Create(r.Context(), req, principal.User.ID)
	if err != nil {
		writeClientError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, client)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}

	client, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeClientError(w, err)
		return
	}

	balances, err := h.svc.GetBalances(r.Context(), id)
	if err != nil {
		writeClientError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"client":   client,
		"balances": balances,
	})
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}

	var req UpdateClientInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	client, err := h.svc.Update(r.Context(), id, req)
	if err != nil {
		writeClientError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, client)
}

func writeClientError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrPhoneTaken):
		httpx.WriteError(w, http.StatusConflict, "phone_taken", err.Error())
	case errors.Is(err, ErrInvalidPhone):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_phone", err.Error())
	case errors.Is(err, ErrInvalidCategory):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_category", err.Error())
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
