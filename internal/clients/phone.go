package clients

import (
	"errors"
	"regexp"
	"strings"
)

var ErrInvalidPhone = errors.New("numéro de téléphone invalide (formats acceptés : 0991234567, 243991234567, +243991234567)")

// canonicalPhonePattern : +243 suivi de 9 chiffres commençant par 8 ou 9.
var canonicalPhonePattern = regexp.MustCompile(`^\+243[89][0-9]{8}$`)

// NormalizePhone normalise un numéro de téléphone RDC vers le format canonique
// +243XXXXXXXXX. Une chaîne vide renvoie ("", nil) : le téléphone reste optionnel.
func NormalizePhone(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}

	digits := sanitizePhone(trimmed)
	if digits == "" {
		return "", ErrInvalidPhone
	}

	var candidate string
	switch {
	case strings.HasPrefix(digits, "243") && len(digits) == 12:
		candidate = "+" + digits
	case strings.HasPrefix(digits, "0") && len(digits) == 10:
		candidate = "+243" + digits[1:]
	case len(digits) == 9 && (digits[0] == '8' || digits[0] == '9'):
		candidate = "+243" + digits
	default:
		return "", ErrInvalidPhone
	}

	if !canonicalPhonePattern.MatchString(candidate) {
		return "", ErrInvalidPhone
	}

	return candidate, nil
}

// sanitizePhone retire les séparateurs usuels et le préfixe international 00.
func sanitizePhone(raw string) string {
	hasPlus := strings.HasPrefix(raw, "+")

	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}

	digits := b.String()
	if !hasPlus && strings.HasPrefix(digits, "00") {
		digits = digits[2:]
	}

	return digits
}
