package auth

import (
	"bytes"
	"testing"
)

func TestNewSessionTokenIsUniqueAndHashed(t *testing.T) {
	t1, h1, err := newSessionToken()
	if err != nil {
		t.Fatalf("newSessionToken: %v", err)
	}
	t2, h2, err := newSessionToken()
	if err != nil {
		t.Fatalf("newSessionToken: %v", err)
	}

	if t1 == "" || t2 == "" {
		t.Fatal("le token ne doit pas être vide")
	}
	if t1 == t2 {
		t.Fatal("deux tokens doivent être différents")
	}
	if len(h1) != 32 {
		t.Fatalf("empreinte SHA-256 attendue sur 32 octets, obtenu %d", len(h1))
	}
	if bytes.Equal(h1, h2) {
		t.Fatal("deux tokens différents doivent produire des empreintes différentes")
	}
	if string(h1) == t1 {
		t.Fatal("l'empreinte ne doit pas contenir le token en clair")
	}
}

func TestHashSessionTokenIsDeterministic(t *testing.T) {
	token := "token-test-123"
	if !bytes.Equal(hashSessionToken(token), hashSessionToken(token)) {
		t.Fatal("le hash d'un même token doit être déterministe")
	}
	if bytes.Equal(hashSessionToken(token), hashSessionToken(token+"x")) {
		t.Fatal("deux tokens distincts doivent produire des hashes distincts")
	}
}
