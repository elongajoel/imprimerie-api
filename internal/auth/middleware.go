package auth

import (
	"context"
	"log"
	"net/http"
	"strings"

	"imprimerie-api/internal/httpx"
)

type contextKey string

const principalContextKey contextKey = "auth.principal"

// WithPrincipal injecte le principal authentifié dans le contexte.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalContextKey, p)
}

// FromContext récupère le principal authentifié depuis le contexte.
func FromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalContextKey).(*Principal)
	return p, ok && p != nil
}

// BearerToken extrait le token de l'en-tête Authorization.
func BearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

// RequireAuth refuse toute requête sans token Bearer valide.
func RequireAuth(svc *Service) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := BearerToken(r)
			if token == "" {
				httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "Authentification requise")
				return
			}

			principal, err := svc.Authenticate(r.Context(), token)
			if err != nil {
				switch err {
				case ErrSessionExpired:
					httpx.WriteError(w, http.StatusUnauthorized, "session_expired", err.Error())
				case ErrUserInactive, ErrDeviceUnauthorized:
					httpx.WriteError(w, http.StatusForbidden, "account_blocked", err.Error())
				default:
					httpx.WriteError(w, http.StatusUnauthorized, "invalid_token", ErrInvalidToken.Error())
				}
				return
			}

			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), principal)))
		})
	}
}

// RequireRole restreint l'accès à une ou plusieurs rôles. À utiliser après RequireAuth.
func RequireRole(roles ...Role) httpx.Middleware {
	allowed := make(map[Role]bool, len(roles))
	for _, role := range roles {
		allowed[role] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, ok := FromContext(r.Context())
			if !ok {
				httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "Authentification requise")
				return
			}
			if !allowed[principal.User.Role] {
				if principal.User.Role != RoleAdmin {
					log.Printf("accès refusé: %s %s par %s (%s)",
						r.Method, r.URL.Path, principal.User.Username, principal.User.Role)
				}
				httpx.WriteError(w, http.StatusForbidden, "forbidden", "Permissions insuffisantes")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
