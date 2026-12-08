package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
)

var (
	grantIDPattern   = regexp.MustCompile(`^g-[0-9a-f]{32}$`)
	gatewayIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

// NewGrantID returns an opaque routing identifier of the form g-<32 hex>.
func NewGrantID() (string, error) {
	suffix, err := randomHex(16)
	if err != nil {
		return "", err
	}

	return grantPrefix + suffix, nil
}

// ValidGrantID reports whether id has the generated grant ID form. SSH
// usernames are matched against this before any policy lookup.
func ValidGrantID(id string) bool {
	return grantIDPattern.MatchString(id)
}
