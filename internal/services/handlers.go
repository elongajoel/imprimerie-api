package services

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

	mux.Handle("GET /api/v1/services", authed(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/services", authed(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/services/{id}", authed(http.HandlerFunc(h.get)))
	mux.Handle("POST /api/v1/services/{id}/cancel", authed(http.HandlerFunc(h.cancel)))

	mux.Handle("GET /api/v1/invoices", authed(http.HandlerFunc(h.listInvoices)))
	mux.Handle("POST /api/v1/invoices", authed(http.HandlerFunc(h.createInvoice)))
	mux.Handle("GET /api/v1/invoices/{id}", authed(http.HandlerFunc(h.getInvoice)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	overdue := r.URL.Query().Get("overdue")

	list, err := h.svc.List(r.Context(), ListServicesFilter{
		ClientID:    r.URL.Query().Get("client_id"),
		Status:      r.URL.Query().Get("status"),
		OverdueOnly: overdue == "1" || overdue == "true",
		Limit:       limit,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"services": list})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req CreateServiceInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	sr, err := h.svc.Create(r.Context(), req, principal.User.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, sr)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrServiceNotFound.Error())
		return
	}

	sr, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sr)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrServiceNotFound.Error())
		return
	}

	sr, err := h.svc.Cancel(r.Context(), id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sr)
}

func (h *Handler) listInvoices(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	invoices, err := h.svc.ListInvoices(r.Context(), r.URL.Query().Get("client_id"), limit)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"invoices": invoices})
}

func (h *Handler) createInvoice(w http.ResponseWriter, r *http.Request) {
	var req CreateInvoiceInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	inv, err := h.svc.CreateInvoice(r.Context(), req, principal.User.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, inv)
}

func (h *Handler) getInvoice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrInvoiceNotFound.Error())
		return
	}

	inv, err := h.svc.GetInvoice(r.Context(), id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, inv)
}

func writeServiceError(w http.ResponseWriter, err error) {
	var blocked *CreditBlockedError

	switch {
	case errors.As(err, &blocked):
		httpx.WriteErrorDetails(w, http.StatusConflict, "credit_blocked", blocked.Error(), blocked)
	case errors.Is(err, ErrClientNotFound):
		httpx.WriteError(w, http.StatusNotFound, "client_not_found", err.Error())
	case errors.Is(err, ErrServiceNotFound):
		httpx.WriteError(w, http.StatusNotFound, "service_not_found", err.Error())
	case errors.Is(err, ErrInvoiceNotFound):
		httpx.WriteError(w, http.StatusNotFound, "invoice_not_found", err.Error())
	case errors.Is(err, ErrNoExchangeRate):
		httpx.WriteError(w, http.StatusConflict, "exchange_rate_missing", err.Error())
	case errors.Is(err, ErrApprovalInvalid):
		httpx.WriteError(w, http.StatusConflict, "approval_invalid", err.Error())
	case errors.Is(err, ErrNotCancellable):
		httpx.WriteError(w, http.StatusConflict, "not_cancellable", err.Error())
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
