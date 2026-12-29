package httpx

import "regexp"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsUUID indique si la chaîne est un UUID au format canonique.
func IsUUID(s string) bool {
	return uuidPattern.MatchString(s)
}
