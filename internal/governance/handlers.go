package governance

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

	mux.Handle("POST /api/v1/approval-requests", authed(http.HandlerFunc(h.createApproval)))
	mux.Handle("GET /api/v1/approval-requests", authed(http.HandlerFunc(h.listApprovals)))
	mux.Handle("GET /api/v1/approval-requests/{id}", authed(http.HandlerFunc(h.getApproval)))
	mux.Handle("POST /api/v1/approval-requests/{id}/review", authed(adminOnly(http.HandlerFunc(h.reviewApproval))))

	mux.Handle("GET /api/v1/credit-exceptions", authed(http.HandlerFunc(h.listCreditExceptions)))

	mux.Handle("GET /api/v1/audit-logs", authed(adminOnly(http.HandlerFunc(h.listAuditLogs))))

	mux.Handle("GET /api/v1/notifications", authed(http.HandlerFunc(h.listNotifications)))
	mux.Handle("POST /api/v1/notifications/{id}/read", authed(http.HandlerFunc(h.markNotificationRead)))

	mux.Handle("POST /api/v1/reminders", authed(http.HandlerFunc(h.createReminder)))
	mux.Handle("GET /api/v1/reminders", authed(http.HandlerFunc(h.listReminders)))

	mux.Handle("POST /api/v1/daily-closings", authed(http.HandlerFunc(h.createClosing)))
	mux.Handle("GET /api/v1/daily-closings", authed(http.HandlerFunc(h.listClosings)))
}

func actorFrom(r *http.Request) Actor {
	p, _ := auth.FromContext(r.Context())
	actor := Actor{UserID: p.User.ID}
	if p.Device != nil {
		actor.DeviceID = &p.Device.ID
	}
	return actor
}

func userFrom(r *http.Request) string {
	p, _ := auth.FromContext(r.Context())
	return p.User.ID
}

func (h *Handler) createApproval(w http.ResponseWriter, r *http.Request) {
	var req CreateApprovalInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	a, err := h.svc.CreateApproval(r.Context(), req, actorFrom(r))
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, a)
}

func (h *Handler) listApprovals(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListApprovals(r.Context(),
		r.URL.Query().Get("status"), r.URL.Query().Get("request_type"),
		r.URL.Query().Get("client_id"), limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"approval_requests": list})
}

func (h *Handler) getApproval(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrApprovalNotFound.Error())
		return
	}
	a, err := h.svc.GetApproval(r.Context(), id)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a)
}

func (h *Handler) reviewApproval(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrApprovalNotFound.Error())
		return
	}
	var req ReviewApprovalInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	a, err := h.svc.ReviewApproval(r.Context(), id, req, actorFrom(r))
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a)
}

func (h *Handler) listCreditExceptions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListCreditExceptions(r.Context(), r.URL.Query().Get("client_id"), limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"credit_exceptions": list})
}

func (h *Handler) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListAuditLogs(r.Context(),
		r.URL.Query().Get("action"), r.URL.Query().Get("entity_type"),
		r.URL.Query().Get("entity_id"), limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"audit_logs": list})
}

func (h *Handler) listNotifications(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	unread := r.URL.Query().Get("unread") == "1" || r.URL.Query().Get("unread") == "true"
	list, err := h.svc.ListNotifications(r.Context(), userFrom(r), unread, limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"notifications": list})
}

func (h *Handler) markNotificationRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotificationNotFound.Error())
		return
	}
	n, err := h.svc.MarkNotificationRead(r.Context(), userFrom(r), id)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, n)
}

func (h *Handler) createReminder(w http.ResponseWriter, r *http.Request) {
	var req CreateReminderInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	rem, err := h.svc.CreateReminder(r.Context(), req, actorFrom(r))
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, rem)
}

func (h *Handler) listReminders(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListReminders(r.Context(), r.URL.Query().Get("client_id"), limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"reminders": list})
}

func (h *Handler) createClosing(w http.ResponseWriter, r *http.Request) {
	var req CreateClosingInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	c, err := h.svc.CreateClosing(r.Context(), req, actorFrom(r))
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, c)
}

func (h *Handler) listClosings(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.svc.ListClosings(r.Context(),
		r.URL.Query().Get("date"), r.URL.Query().Get("cash_account_id"), limit)
	if err != nil {
		writeGovError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"daily_closings": list})
}

func writeGovError(w http.ResponseWriter, err error) {
	var validation *ErrValidation

	switch {
	case errors.As(err, &validation):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", validation.Message)
	case errors.Is(err, ErrApprovalNotFound), errors.Is(err, ErrClientNotFound),
		errors.Is(err, ErrServiceNotFound), errors.Is(err, ErrAdvanceNotFound),
		errors.Is(err, ErrAccountNotFound), errors.Is(err, ErrNotificationNotFound),
		errors.Is(err, ErrClosingNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrNotPending):
		httpx.WriteError(w, http.StatusConflict, "not_pending", err.Error())
	case errors.Is(err, ErrSelfReview):
		httpx.WriteError(w, http.StatusForbidden, "self_review_forbidden", err.Error())
	case errors.Is(err, ErrDuplicatePending):
		httpx.WriteError(w, http.StatusConflict, "duplicate_pending", err.Error())
	case errors.Is(err, ErrClosingExists):
		httpx.WriteError(w, http.StatusConflict, "closing_exists", err.Error())
	default:
		log.Printf("erreur interne governance: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
