package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// APIError est la forme standardisée de toute erreur JSON renvoyée par l'API.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type errorEnvelope struct {
	Error APIError `json:"error"`
}

// WriteJSON écrit une réponse JSON avec le statut HTTP donné.
func WriteJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if data == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(data); err != nil {
		// La réponse est déjà partiellement écrite : on ne peut que logguer côté appelant.
		return
	}
}

// WriteError écrit une erreur standardisée {"error": {"code", "message"}}.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, errorEnvelope{Error: APIError{Code: code, Message: message}})
}

// WriteErrorDetails écrit une erreur standardisée avec des détails structurés.
func WriteErrorDetails(w http.ResponseWriter, status int, code, message string, details any) {
	WriteJSON(w, status, errorEnvelope{Error: APIError{Code: code, Message: message, Details: details}})
}

// DecodeJSON décode le corps JSON dans dst avec des garde-fous (taille, champs inconnus).
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 Mo maximum

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return describeDecodeError(err)
	}

	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("le corps de la requête doit contenir un seul objet JSON")
	}

	return nil
}

func describeDecodeError(err error) error {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError

	switch {
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("JSON invalide à la position %d", syntaxErr.Offset)
	case errors.As(err, &typeErr):
		return fmt.Errorf("type invalide pour le champ %q", typeErr.Field)
	case errors.Is(err, io.EOF):
		return errors.New("le corps de la requête est vide")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return fmt.Errorf("champ inconnu %s", strings.TrimPrefix(err.Error(), "json: unknown field "))
	default:
		if strings.Contains(err.Error(), "request body too large") {
			return errors.New("corps de requête trop volumineux (max 1 Mo)")
		}
		return errors.New("corps de requête JSON invalide")
	}
}
