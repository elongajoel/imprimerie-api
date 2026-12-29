package settings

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

// RegisterRoutes déclare les routes de paramétrage (taux, réglages métier, caisses).
func RegisterRoutes(mux *http.ServeMux, svc *Service, authSvc *auth.Service) {
	h := &Handler{svc: svc}

	authed := auth.RequireAuth(authSvc)
	adminOnly := auth.RequireRole(auth.RoleAdmin)

	mux.Handle("GET /api/v1/exchange-rates/latest", authed(http.HandlerFunc(h.latestRate)))
	mux.Handle("GET /api/v1/exchange-rates", authed(http.HandlerFunc(h.listRates)))
	mux.Handle("POST /api/v1/exchange-rates", authed(adminOnly(http.HandlerFunc(h.createRate))))

	mux.Handle("GET /api/v1/settings", authed(http.HandlerFunc(h.getBusinessSettings)))
	mux.Handle("PUT /api/v1/settings", authed(adminOnly(http.HandlerFunc(h.updateBusinessSettings))))

	mux.Handle("GET /api/v1/cash-accounts", authed(http.HandlerFunc(h.listCashAccounts)))
	mux.Handle("POST /api/v1/cash-accounts", authed(adminOnly(http.HandlerFunc(h.createCashAccount))))
	mux.Handle("PATCH /api/v1/cash-accounts/{id}", authed(adminOnly(http.HandlerFunc(h.updateCashAccount))))
}

func (h *Handler) latestRate(w http.ResponseWriter, r *http.Request) {
	rate, err := h.svc.LatestExchangeRate(r.Context())
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rate)
}

func (h *Handler) listRates(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rates, err := h.svc.ListExchangeRates(r.Context(), limit)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exchange_rates": rates})
}

type createRateRequest struct {
	CDFPerUSD     int64  `json:"cdf_per_usd"`
	EffectiveDate string `json:"effective_date"`
}

func (h *Handler) createRate(w http.ResponseWriter, r *http.Request) {
	var req createRateRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	rate, err := h.svc.CreateExchangeRate(r.Context(), req.CDFPerUSD, req.EffectiveDate, principal.User.ID)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, rate)
}

func (h *Handler) getBusinessSettings(w http.ResponseWriter, r *http.Request) {
	b, err := h.svc.GetBusinessSettings(r.Context())
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

func (h *Handler) updateBusinessSettings(w http.ResponseWriter, r *http.Request) {
	var req UpdateBusinessSettingsInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	b, err := h.svc.UpdateBusinessSettings(r.Context(), req, principal.User.ID)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

func (h *Handler) listCashAccounts(w http.ResponseWriter, r *http.Request) {
	includeInactive := r.URL.Query().Get("include_inactive") == "1" || r.URL.Query().Get("include_inactive") == "true"

	accounts, err := h.svc.ListCashAccounts(r.Context(), includeInactive)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cash_accounts": accounts})
}

func (h *Handler) createCashAccount(w http.ResponseWriter, r *http.Request) {
	var req CreateCashAccountInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	principal, _ := auth.FromContext(r.Context())

	account, err := h.svc.CreateCashAccount(r.Context(), req, principal.User.ID)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, account)
}

func (h *Handler) updateCashAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", ErrNotFound.Error())
		return
	}

	var req UpdateCashAccountInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}

	account, err := h.svc.UpdateCashAccount(r.Context(), id, req)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, account)
}

func writeSettingsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrNameTaken):
		httpx.WriteError(w, http.StatusConflict, "name_taken", err.Error())
	case errors.Is(err, ErrInvalidInput):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
	}
}
