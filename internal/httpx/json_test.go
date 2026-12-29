package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusUnauthorized, "invalid_credentials", "Identifiants invalides")

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("statut attendu 401, obtenu %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type inattendu: %s", got)
	}

	var body errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("JSON invalide: %v", err)
	}
	if body.Error.Code != "invalid_credentials" || body.Error.Message == "" {
		t.Fatalf("enveloppe inattendue: %+v", body)
	}
}

func TestDecodeJSONRejectsUnknownFields(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"username":"x","inconnu":1}`))

	var dst struct {
		Username string `json:"username"`
	}
	if err := DecodeJSON(rec, req, &dst); err == nil {
		t.Fatal("un champ inconnu doit être rejeté")
	}
}

func TestDecodeJSONAcceptsValidBody(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"username":"comptable"}`))

	var dst struct {
		Username string `json:"username"`
	}
	if err := DecodeJSON(rec, req, &dst); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if dst.Username != "comptable" {
		t.Fatalf("valeur inattendue: %q", dst.Username)
	}
}

func TestCORSPreflight(t *testing.T) {
	origin := "http://localhost:5173"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("le handler ne doit pas être appelé sur un préflight")
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
	req.Header.Set("Origin", origin)

	CORS(origin)(next).ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("statut attendu 204, obtenu %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("en-tête CORS inattendu: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatal("l'en-tête Authorization doit être autorisé")
	}
}

func TestCORSRejectsUnknownOrigin(t *testing.T) {
	origin := "http://localhost:5173"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "http://evil.example.com")

	CORS(origin)(next).ServeHTTP(rec, req)

	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("une origine inconnue ne doit pas être autorisée")
	}
}
