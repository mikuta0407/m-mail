package auth

import (
	"crypto/hmac"
	"crypto/sha256"
)

// DeriveCSRFKey derives the 32-byte gorilla/csrf key from the session
// authentication key, so the two never share key material directly.
func DeriveCSRFKey(sessionAuthKey []byte) []byte {
	mac := hmac.New(sha256.New, sessionAuthKey)
	mac.Write([]byte("m-mail csrf"))
	return mac.Sum(nil)
}
