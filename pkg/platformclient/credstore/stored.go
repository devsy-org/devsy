package credstore

import (
	"errors"
	"slices"
)

// Stored is everything the store holds. Load picks one login; a caller that
// must act on every login, such as logout, uses this instead.
type Stored struct {
	// Logins holds each readable login once, the keychain entry first.
	Logins []Credential
	// Unreadable is set when an entry exists but cannot be used, for example a
	// malformed one or one with a bad organization ID.
	Unreadable bool
	// KeychainUnreadable is set when the OS keychain could not be read, so a
	// login may sit there that LoadAll cannot see.
	KeychainUnreadable bool
}

// LoadAll returns every login in the keychain and in the fallback file. An
// unreadable keychain entry never hides a readable file login, and the other
// way round.
func (s *Store) LoadAll() Stored {
	var stored Stored
	value, err := s.keychain.Get()
	switch {
	case err == nil:
		stored.add(decode([]byte(value)))
	case !errors.Is(err, errKeychainNotFound):
		stored.KeychainUnreadable = true
	}
	stored.add(s.loadFile())
	return stored
}

func (st *Stored) add(cred Credential, err error) {
	switch {
	case err == nil:
		if !slices.ContainsFunc(st.Logins, func(have Credential) bool {
			return have.GatewayURL.Equal(cred.GatewayURL) && have.Token.Equal(cred.Token)
		}) {
			st.Logins = append(st.Logins, cred)
		}
	case !errors.Is(err, ErrNotLoggedIn):
		st.Unreadable = true
	}
}
