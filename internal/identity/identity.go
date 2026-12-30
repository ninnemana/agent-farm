package identity

import (
	"crypto/sha256"
	"encoding/hex"
)

// NamespaceForSubject returns the fixed namespace and User name for an OIDC subject.
func NamespaceForSubject(subject string) string {
	digest := sha256.Sum256([]byte(subject))
	return "u-" + hex.EncodeToString(digest[:16])
}
