package credstore

import (
	"crypto/subtle"
	"fmt"
	"io"
	"log/slog"
)

const secretPlaceholder = "[redacted]"

// Secret holds a value that must never reach output, such as a session token.
// Every way of printing or encoding it gives a placeholder, also when it sits in
// a slice, a map or an unexported field. The value is behind a pointer, so even
// fmt's reflection over an unexported field prints an address, not the text.
// Reveal returns the raw value, and only code that sends it to the gateway or
// writes the store may call it.
type Secret struct{ value *string }

// NewSecret wraps a raw value.
func NewSecret(value string) Secret { return Secret{value: &value} }

// Reveal returns the raw value.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// IsZero reports whether the secret is empty.
func (s Secret) IsZero() bool { return s.Reveal() == "" }

// Equal compares two secrets in constant time.
func (s Secret) Equal(other Secret) bool {
	return subtle.ConstantTimeCompare([]byte(s.Reveal()), []byte(other.Reveal())) == 1
}

// String returns a placeholder.
func (Secret) String() string { return secretPlaceholder }

// GoString returns a placeholder.
func (Secret) GoString() string { return secretPlaceholder }

// Format prints the placeholder for every verb.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, secretPlaceholder) }

// LogValue logs the placeholder.
func (Secret) LogValue() slog.Value { return slog.StringValue(secretPlaceholder) }

// MarshalText encodes the placeholder. JSON uses it too. The stored format is
// written from plain strings in the store, never from this type.
func (Secret) MarshalText() ([]byte, error) { return []byte(secretPlaceholder), nil }

// isPlaceholder reports whether the value is the text that printing a Secret gives.
func (s Secret) isPlaceholder() bool { return s.Equal(NewSecret(secretPlaceholder)) }

// GatewayURL is the address of a gateway as it was stored. It can hold a user
// name, a password, a path, a query and a fragment, so every way of printing or
// encoding it gives GatewayLabel, which is a checked scheme, host and port only.
// Reveal returns the stored text for requests.
type GatewayURL struct{ value *string }

// NewGatewayURL wraps a stored gateway URL.
func NewGatewayURL(value string) GatewayURL { return GatewayURL{value: &value} }

// Reveal returns the stored URL.
func (g GatewayURL) Reveal() string {
	if g.value == nil {
		return ""
	}
	return *g.value
}

// IsZero reports whether the URL is empty.
func (g GatewayURL) IsZero() bool { return g.Reveal() == "" }

// Equal compares the stored text of two URLs.
func (g GatewayURL) Equal(other GatewayURL) bool { return g.Reveal() == other.Reveal() }

// String returns the label.
func (g GatewayURL) String() string { return GatewayLabel(g.Reveal()) }

// GoString returns the label.
func (g GatewayURL) GoString() string { return g.String() }

// Format prints the label for every verb.
func (g GatewayURL) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, g.String()) }

// LogValue logs the label.
func (g GatewayURL) LogValue() slog.Value { return slog.StringValue(g.String()) }

// MarshalText encodes the label. JSON uses it too.
func (g GatewayURL) MarshalText() ([]byte, error) { return []byte(g.String()), nil }
