package reports

import (
	"errors"
	"log"
	"net/http"

	"imprimerie-api/internal/auth"
	"imprimerie-api/internal/httpx"
)

type Handler struct {
	svc *Service
}

func RegisterRoutes(mux *http.ServeMux, svc *Service, authSvc *auth.Service) {
	h := &Handler{svc: svc}
	authed := auth.RequireAuth(authSvc)

	mux.Handle("GET /api/v1/dashboard", authed(http.HandlerFunc(h.dashboard)))
	mux.Handle("GET /api/v1/reports/summary", authed(http.HandlerFunc(h.summary)))
}

func (h *Handler) dashboard(w http.ResponseWriter, r *http.Request) {
	d, err := h.svc.Dashboard(r.Context(), r.URL.Query().Get("date"))
	if err != nil {
		writeReportError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, d)
}

func (h *Handler) summary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s, err := h.svc.Summary(r.Context(), q.Get("from"), q.Get("to"), q.Get("group_by"))
	if err != nil {
		writeReportError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

func writeReportError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	if errors.As(err, &validation) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "validation_error", validation.Error())
		return
	}
	log.Printf("erreur interne reports: %v", err)
	httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "Erreur interne du serveur")
}
