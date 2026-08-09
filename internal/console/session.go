package console

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
)

// NewToken generates a URL-safe random token.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// SessionKey returns a session key with namespace prefix.
func SessionKey(prefix, token string) string {
	return prefix + token
}

// ErrorResponse writes a JSON error body with a status code.
func ErrorResponse(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	http.Error(w, fmt.Sprintf(`{"error":%q}`, message), code)
}
