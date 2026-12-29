package clients

import (
	"errors"
	"testing"
)

func TestNormalizePhoneValid(t *testing.T) {
	cases := map[string]string{
		"0991234567":      "+243991234567",
		"0991 234 567":    "+243991234567",
		"0991-234-567":    "+243991234567",
		"(0991) 234 567":  "+243991234567",
		"+243991234567":   "+243991234567",
		"+243 99 123 45 67": "+243991234567",
		"243991234567":    "+243991234567",
		"00243991234567":  "+243991234567",
		"991234567":       "+243991234567",
		"0811234567":      "+243811234567",
		"0891234567":      "+243891234567",
	}

	for input, want := range cases {
		got, err := NormalizePhone(input)
		if err != nil {
			t.Fatalf("%q: erreur inattendue %v", input, err)
		}
		if got != want {
			t.Fatalf("%q: obtenu %q, attendu %q", input, got, want)
		}
	}
}

func TestNormalizePhoneEmpty(t *testing.T) {
	got, err := NormalizePhone("   ")
	if err != nil || got != "" {
		t.Fatalf("chaîne vide: obtenu %q, %v", got, err)
	}
}

func TestNormalizePhoneInvalid(t *testing.T) {
	cases := []string{
		"12345",
		"0100000000",
		"+243123456789",
		"+24399123456",   // trop court
		"+2439912345678", // trop long
		"abcdefghij",
		"0991 234 567 8",
	}

	for _, input := range cases {
		if _, err := NormalizePhone(input); !errors.Is(err, ErrInvalidPhone) {
			t.Fatalf("%q: attendu ErrInvalidPhone, obtenu %v", input, err)
		}
	}
}
