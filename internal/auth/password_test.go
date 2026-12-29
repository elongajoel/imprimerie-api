package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestHashPasswordTooShort(t *testing.T) {
	if _, err := HashPassword("court"); !errors.Is(err, ErrPasswordTooWeak) {
		t.Fatalf("attendu ErrPasswordTooWeak, obtenu %v", err)
	}
}

func TestHashPasswordVerifyRoundTrip(t *testing.T) {
	hash, err := HashPassword("MotDePasse#2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=2,p=4$") {
		t.Fatalf("format PHC inattendu: %s", hash)
	}

	ok, err := VerifyPassword(hash, "MotDePasse#2026")
	if err != nil {
		t.Fatalf("VerifyPassword: %v", err)
	}
	if !ok {
		t.Fatal("le bon mot de passe devrait être accepté")
	}

	ok, err = VerifyPassword(hash, "mauvais-mot-de-passe")
	if err != nil {
		t.Fatalf("VerifyPassword (mauvais): %v", err)
	}
	if ok {
		t.Fatal("un mauvais mot de passe ne doit pas être accepté")
	}
}

func TestHashPasswordUsesRandomSalt(t *testing.T) {
	h1, err := HashPassword("MotDePasse#2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	h2, err := HashPassword("MotDePasse#2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if h1 == h2 {
		t.Fatal("deux hashes du même mot de passe doivent différer (sel aléatoire)")
	}
}

func TestVerifyPasswordMalformed(t *testing.T) {
	cases := []string{
		"",
		"pas-un-hash",
		"$argon2i$v=19$m=65536,t=2,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=18$m=65536,t=2,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=65536,t=2,p=4$!!!$aGFzaA",
		"$argon2id$v=19$m=65536,t=2,p=4$c2FsdA$!!!",
	}

	for _, encoded := range cases {
		if _, err := VerifyPassword(encoded, "MotDePasse#2026"); !errors.Is(err, ErrMalformedHash) {
			t.Fatalf("hash %q: attendu ErrMalformedHash, obtenu %v", encoded, err)
		}
	}
}
