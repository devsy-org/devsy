// Package credstore keeps the gateway session token in the OS keychain. Where
// no keychain works it falls back to a file with mode 0600.
package credstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"time"
)

// Service is the keychain service name. It differs from the one used by the
// managed secret store, so the two never share entries.
const Service = "sh.devsy.gateway"

const (
	account  = "session"
	fileName = "gateway-credentials.json"
)

// ErrNotLoggedIn means no credential is stored.
var ErrNotLoggedIn = errors.New("not logged in")

// maxKeychainBytes keeps the value under the smallest limit of the platform
// keychains (Windows allows 2560 bytes). A larger value goes to the file.
const maxKeychainBytes = 2400

// ErrUnconfirmed means Delete could not tell whether the OS keychain is clear.
// Callers can print it as a warning, because the local file is already gone.
var ErrUnconfirmed = errors.New("could not confirm removal from the OS keychain")

// ErrKeychainUnreadable means no login was found and the OS keychain could not
// be read, so a login may still be stored there. It wraps ErrNotLoggedIn, so a
// caller that only checks for that still takes the log-in path, which writes the
// file fallback when the keychain stays unavailable. Callers must test for this
// error before ErrNotLoggedIn, and must still call Delete on logout, because a
// token may sit in the locked keychain.
var ErrKeychainUnreadable = fmt.Errorf(
	"%w: could not read the OS keychain; unlock it or log in again", ErrNotLoggedIn,
)

// KeychainUnreadableWarning is the one line commands print for
// ErrKeychainUnreadable. It never carries the keychain or OS error text.
const KeychainUnreadableWarning = "could not read the OS keychain; a login may still be stored there"

// orgIDPattern is the set of characters an organization ID may have. The ID is
// meant for request paths, so slashes, dots alone, escapes and whitespace stay out.
var orgIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ValidOrgID reports whether id is safe to store and to place in a request path.
func ValidOrgID(id string) bool {
	return id != "." && id != ".." && orgIDPattern.MatchString(id)
}

var (
	errInvalidOrgID = errors.New("organization ID is not valid")
	errUnreadable   = errors.New("stored gateway credential is unreadable")
	errStale        = errors.New("could not replace the session token held in the OS keychain")
	errStillStored  = errors.New("could not remove the session token from the OS keychain")
	// errRedactedToken means the token is the placeholder that printing a
	// Secret gives, so it came from printed output and is no session token.
	errRedactedToken = errors.New("the saved token is the redaction placeholder")
)

// Credential is the login for one gateway.
type Credential struct {
	GatewayURL GatewayURL `json:"gatewayUrl"`
	Token      Secret     `json:"token"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	UserID     string     `json:"userId,omitempty"`
	// OrgID is the organization chosen at login. Logins saved before it existed
	// have none.
	OrgID string `json:"orgId,omitempty"`
	// SavedAt is set by Save. Load uses it to pick the newest of a keychain and
	// a file login.
	SavedAt time.Time `json:"savedAt"`
}

// nilPlaceholder is what a nil *Credential prints and logs.
const nilPlaceholder = "Credential{nil}"

// String hides the token and shows the gateway as a scheme and host only, so a
// credential printed by mistake stays safe. It is safe on a nil pointer. The
// token and URL types also hide themselves, so a Credential that sits in a
// slice, a map or another struct stays safe without reaching this method.
func (c *Credential) String() string {
	if c == nil {
		return nilPlaceholder
	}
	return fmt.Sprintf(
		"Credential{GatewayURL:%s UserID:%s OrgID:%s ExpiresAt:%s Token:%s}",
		c.GatewayURL, c.UserID, c.OrgID, c.ExpiresAt.Format(time.RFC3339), c.Token,
	)
}

// Format prints String for every verb that fmt hands to a Formatter. Without it
// fmt calls String only for verbs that suit a string.
func (c *Credential) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }

// GoString matches String for the %#v verb.
func (c *Credential) GoString() string { return c.String() }

// LogValue hides the token in structured logs. A nil pointer logs a fixed text.
func (c *Credential) LogValue() slog.Value {
	if c == nil {
		return slog.StringValue(nilPlaceholder)
	}
	return slog.GroupValue(
		slog.Any("gatewayUrl", c.GatewayURL),
		slog.String("userId", c.UserID),
		slog.String("orgId", c.OrgID),
		slog.Time("expiresAt", c.ExpiresAt),
	)
}

// Expired reports whether the session has run out at now.
func (c Credential) Expired(now time.Time) bool { return !now.Before(c.ExpiresAt) }

func (c Credential) validate() error {
	if c.GatewayURL.IsZero() || c.Token.IsZero() || c.ExpiresAt.IsZero() {
		return errors.New("incomplete gateway credential")
	}
	if c.Token.isPlaceholder() {
		return errRedactedToken
	}
	if c.OrgID != "" && !ValidOrgID(c.OrgID) {
		return errInvalidOrgID
	}
	return nil
}

// Store saves and loads the credential. Only one login is kept, because the
// gateway session is a single account.
type Store struct {
	keychain keychain
	dir      func() (string, error)
	now      func() time.Time
}

// New returns a store on the OS keychain. The fallback file sits next to the
// Devsy config file.
func New() *Store {
	return &Store{keychain: systemKeychain{}, dir: configDir, now: time.Now}
}

// Save stores the credential in the keychain. When the keychain does not work
// it writes a file with mode 0600 and returns a one-line warning that names it.
// The warning never contains the token.
func (s *Store) Save(cred Credential) (warning string, err error) {
	if err := cred.validate(); err != nil {
		return "", err
	}
	cred.SavedAt = s.now().UTC()
	data, err := json.Marshal(cred.wire())
	if err != nil {
		return "", errors.New("encode gateway credential")
	}
	if len(data) <= maxKeychainBytes && s.keychain.Set(string(data)) == nil {
		return s.removeOldFile(), nil
	}
	return s.saveToFile(data)
}

// Load returns the stored credential, or ErrNotLoggedIn. It does not check the
// expiry. When both the keychain and the file hold a login, the one saved last
// wins, so a leftover from a locked keychain or a failed file removal never
// hides a newer login. When the keychain cannot be read, Load uses the file if
// there is one. With no file it returns ErrKeychainUnreadable, which wraps
// ErrNotLoggedIn, because a login may be stored where Load cannot see it.
func (s *Store) Load() (Credential, error) {
	value, err := s.keychain.Get()
	if err != nil {
		return s.loadWithoutKeychain(err)
	}
	cred, err := decode([]byte(value))
	if err != nil {
		return s.newerFileOr(err, rejectedSavedAt([]byte(value)))
	}
	fromFile, fileErr := s.loadFile()
	if fileErr == nil && fromFile.SavedAt.After(cred.SavedAt) {
		return fromFile, nil
	}
	return cred, nil
}

// rejectedSavedAt reads only the save time of an entry that decode refused.
func rejectedSavedAt(data []byte) time.Time {
	var entry struct {
		SavedAt time.Time `json:"savedAt"`
	}
	if json.Unmarshal(data, &entry) != nil {
		return time.Time{}
	}
	return entry.SavedAt
}

// Delete removes the credential from the keychain and the file. It always
// removes the file. It returns ErrUnconfirmed when it cannot tell that the
// keychain is clear, even if a file existed, because an entry saved before the
// keychain locked may remain. Once the keychain is readable again, Load returns
// that entry, so the caller should show the error as a warning and offer a
// retry. The result joins the keychain and file errors, so callers test it with
// errors.Is and never compare it with ==.
func (s *Store) Delete() error {
	return errors.Join(s.clearKeychain(), s.removeFile())
}

// newerFileOr returns the file login when it was saved after a keychain entry
// that was refused, so a refused leftover never hides a newer valid login.
// Otherwise it returns the refusal. savedAt is zero when the entry did not
// parse, and then the refusal stands.
func (s *Store) newerFileOr(refused error, savedAt time.Time) (Credential, error) {
	if savedAt.IsZero() {
		return Credential{}, refused
	}
	fromFile, err := s.loadFile()
	if err == nil && fromFile.SavedAt.After(savedAt) {
		return fromFile, nil
	}
	return Credential{}, refused
}

// removeOldFile drops a fallback file that the keychain write replaced. A
// failure is only a warning, because the keychain already holds the login.
func (s *Store) removeOldFile() string {
	if s.removeFile() == nil {
		return ""
	}
	path, err := s.filePath()
	if err != nil {
		return "could not remove the old credential file; delete it by hand"
	}
	return fmt.Sprintf("could not remove the old credential file %s; delete it by hand", path)
}

func (s *Store) loadWithoutKeychain(keychainErr error) (Credential, error) {
	cred, err := s.loadFile()
	if errors.Is(err, ErrNotLoggedIn) && !errors.Is(keychainErr, errKeychainNotFound) {
		return Credential{}, ErrKeychainUnreadable
	}
	return cred, err
}

func (s *Store) clearKeychain() error {
	if s.keychain.Delete() == nil {
		return nil
	}
	_, err := s.keychain.Get()
	switch {
	case errors.Is(err, errKeychainNotFound):
		return nil
	case err == nil:
		return errStillStored
	}
	return ErrUnconfirmed
}

func decode(data []byte) (Credential, error) {
	var w wireCredential
	if err := json.Unmarshal(data, &w); err != nil {
		return Credential{}, errUnreadable
	}
	cred := w.credential()
	switch err := cred.validate(); {
	case errors.Is(err, errRedactedToken):
		return Credential{}, fmt.Errorf("%w: %w", errUnreadable, err)
	case err != nil:
		return Credential{}, errUnreadable
	}
	return cred, nil
}

func (s *Store) saveToFile(data []byte) (string, error) {
	path, err := s.writeFile(data)
	if err != nil {
		return "", err
	}
	// Load prefers the keychain, so an older entry there would shadow the new file.
	if err := s.dropKeychainEntry(); err != nil {
		_ = s.removeFile()
		return "", err
	}
	return fmt.Sprintf(
		"OS keychain not used; the session token is stored in %s (mode 0600)", path,
	), nil
}

func (s *Store) dropKeychainEntry() error {
	if s.keychain.Delete() == nil {
		return nil
	}
	if _, err := s.keychain.Get(); err == nil {
		return errStale
	}
	return nil
}
