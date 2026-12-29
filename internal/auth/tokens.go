package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const sessionTokenBytes = 32

// newSessionToken génère un token opaque (base64url) et son empreinte SHA-256.
// Seule l'empreinte est stockée en base ; le token en clair n'est renvoyé qu'une fois.
func newSessionToken() (token string, hash []byte, err error) {
	raw := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("génération du token: %w", err)
	}

	token = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))

	return token, sum[:], nil
}

// hashSessionToken calcule l'empreinte d'un token présenté par un client.
func hashSessionToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
