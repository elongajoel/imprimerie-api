package treasury

import (
	"errors"
	"log"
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
	adminOnly := auth.RequireRole(auth.RoleAdmin)

	mux.Handle("POST /api/v1/payments", authed(http.HandlerFunc(h.createPayment)))
	mux.Handle("GET /api/v1/payments", authed(http.HandlerFunc(h.listPayments)))
	mux.Handle("GET /api/v1/payments/{id}", authed(http.HandlerFunc(h.getPayment)))
	mux.Handle("POST /api/v1/payments/{id}/reverse", authed(adminOnly(http.HandlerFunc(h.reversePayment))))

	mux.Handle("GET /api/v1/advances", authed(http.HandlerFunc(h.listAdvances)))
	mux.Handle("GET /api/v1/advances/{id}", authed(http.HandlerFunc(h.getAdvance)))
	mux.Handle("POST /api/v1/advances/{id}/use", authed(http.HandlerFunc(h.useAdvance)))
	mux.Handle("POST /api/v1/advances/{id}/refund", authed(http.HandlerFunc(h.refundAdvance)))

	mux.Handle("POST /api/v1/expenses", authed(http.HandlerFunc(h.createExpense)))
	mux.Handle("GET /api/v1/expenses", authed(http.HandlerFunc(h.listExpenses)))
	mux.Handle("POST /api/v1/expenses/{id}/reverse", authed(adminOnly(http.HandlerFunc(h.reverseExpense))))

	mux.Handle("POST /api/v1/transfers", authed(http.HandlerFunc(h.createTransfer)))
	mux.Handle("GET /api/v1/transfers", authed(http.HandlerFunc(h.listTransfers)))
	mux.Handle("GET /api/v1/cash-transactions", authed(http.HandlerFunc(h.listCashTransactions)))
}

func actorFrom(r *http.Request) Actor {
	p, _ := auth.FromContext(r.Context())
	actor := Actor{UserID: p.User.ID}
	if p.Device != nil {
		actor.DeviceID = &p.Device.ID
	}
	return actor
}

func (h *Handler) createPayment(w http.ResponseWriter, r *http.Request) {
	var req CreatePaymentInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	p, err := h.svc.CreatePayment(r.Context(), req, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, p)
}

func (h *Handler) listPayments(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListPayments(r.Context(),
		r.URL.Query().Get("client_id"), r.URL.Query().Get("cash_account_id"), limit)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"payments": list})
}

func (h *Handler) getPayment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrPaymentNotFound.Error())
		return
	}
	p, err := h.svc.GetPayment(r.Context(), id)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

type reverseRequest struct {
	Reason string `json:"reason"`
}

func (h *Handler) reversePayment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrPaymentNotFound.Error())
		return
	}

	var req reverseRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	p, err := h.svc.ReversePayment(r.Context(), id, req.Reason, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (h *Handler) listAdvances(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	available := r.URL.Query().Get("available") == "1" || r.URL.Query().Get("available") == "true"

	list, err := h.svc.ListAdvances(r.Context(), r.URL.Query().Get("client_id"), available, limit)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"advances": list})
}

func (h *Handler) getAdvance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrAdvanceNotFound.Error())
		return
	}

	adv, movements, err := h.svc.GetAdvance(r.Context(), id)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"advance": adv, "movements": movements})
}

func (h *Handler) useAdvance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrAdvanceNotFound.Error())
		return
	}

	var req UseAdvanceInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	result, err := h.svc.UseAdvance(r.Context(), id, req, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) refundAdvance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrAdvanceNotFound.Error())
		return
	}

	var req RefundAdvanceInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	movement, adv, err := h.svc.RefundAdvance(r.Context(), id, req, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"movement": movement, "advance": adv})
}

func (h *Handler) createExpense(w http.ResponseWriter, r *http.Request) {
	var req CreateExpenseInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	e, err := h.svc.CreateExpense(r.Context(), req, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, e)
}

func (h *Handler) listExpenses(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListExpenses(r.Context(),
		r.URL.Query().Get("from"), r.URL.Query().Get("to"), limit)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"expenses": list})
}

func (h *Handler) reverseExpense(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrExpenseNotFound.Error())
		return
	}

	var req reverseRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	e, err := h.svc.ReverseExpense(r.Context(), id, req.Reason, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, e)
}

func (h *Handler) createTransfer(w http.ResponseWriter, r *http.Request) {
	var req CreateTransferInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	t, err := h.svc.CreateTransfer(r.Context(), req, actorFrom(r))
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, t)
}

func (h *Handler) listTransfers(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListTransfers(r.Context(), limit)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"transfers": list})
}

func (h *Handler) listCashTransactions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListCashTransactions(r.Context(), r.URL.Query().Get("cash_account_id"), limit)
	if err != nil {
		writeTreasuryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cash_transactions": list})
}

func writeTreasuryError(w http.ResponseWriter, err error) {
	var validation *ErrValidation

	switch {
	case errors.As(err, &validation):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", validation.Message)
	case errors.Is(err, ErrPaymentNotFound), errors.Is(err, ErrExpenseNotFound),
		errors.Is(err, ErrAdvanceNotFound), errors.Is(err, ErrAccountNotFound),
		errors.Is(err, ErrClientNotFound), errors.Is(err, ErrServiceNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrAlreadyReversed):
		httpx.WriteError(w, http.StatusConflict, "already_reversed", err.Error())
	case errors.Is(err, ErrAdvanceInUse):
		httpx.WriteError(w, http.StatusConflict, "advance_in_use", err.Error())
	case errors.Is(err, ErrApprovalInvalid):
		httpx.WriteError(w, http.StatusConflict, "approval_invalid", err.Error())
	case errors.Is(err, ErrNoExchangeRate):
		httpx.WriteError(w, http.StatusConflict, "exchange_rate_missing", err.Error())
	case errors.Is(err, ErrOverAllocated):
		httpx.WriteError(w, http.StatusConflict, "over_allocated", err.Error())
	case errors.Is(err, ErrAllocationExceeds):
		httpx.WriteError(w, http.StatusConflict, "allocation_exceeds_balance", err.Error())
	case errors.Is(err, ErrAdvanceExceeds):
		httpx.WriteError(w, http.StatusConflict, "advance_exceeds_remaining", err.Error())
	case errors.Is(err, ErrCurrencyMismatch):
		httpx.WriteError(w, http.StatusConflict, "currency_mismatch", err.Error())
	case errors.Is(err, ErrAccountInactive):
		httpx.WriteError(w, http.StatusConflict, "account_inactive", err.Error())
	case errors.Is(err, ErrSameAccount):
		httpx.WriteError(w, http.StatusConflict, "same_account", err.Error())
	case errors.Is(err, ErrNothingToSettle):
		httpx.WriteError(w, http.StatusConflict, "nothing_to_settle", err.Error())
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error",
			strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
	default:
		log.Printf("erreur interne treasury: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
