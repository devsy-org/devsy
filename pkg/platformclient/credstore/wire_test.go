package credstore

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Saved before the token and URL got their own types. The bytes must never change.
const (
	savedFull = `{"gatewayUrl":"https://gateway.example:8443","token":"fixture-token-abc",` +
		`"expiresAt":"2030-01-02T03:04:05Z","userId":"u1","orgId":"o1",` +
		`"savedAt":"2029-12-31T00:00:00Z"}`
	savedMinimal = `{"gatewayUrl":"https://gateway.example:8443","token":"fixture-token-abc",` +
		`"expiresAt":"2030-01-02T03:04:05Z","savedAt":"2029-12-31T00:00:00Z"}`
)

// savedWithPath holds a URL that differs from its label, so a store that wrote the label shows.
const savedWithPath = `{"gatewayUrl":"https://gateway.example:8443/base/path?x=1","token":"fixture-token-abc",` +
	`"expiresAt":"2030-01-02T03:04:05Z","savedAt":"2029-12-31T00:00:00Z"}`

func (s *StoreSuite) storeSavedAt(at time.Time) *Store {
	st := s.store()
	st.now = func() time.Time { return at }
	return st
}

func (s *StoreSuite) TestSavedLoginKeepsItsBytes() {
	for _, fixture := range []string{savedFull, savedMinimal, savedWithPath} {
		s.fake.value, s.fake.has = fixture, true
		got, err := s.store().Load()
		s.Require().NoError(err)
		s.Equal("fixture-token-abc", got.Token.Reveal())
		s.Contains(fixture, got.GatewayURL.Reveal())
		s.Contains(fixture, got.Token.Reveal())

		_, err = s.storeSavedAt(got.SavedAt).Save(got)
		s.Require().NoError(err)
		s.Equal(fixture, s.fake.value)
	}
}

func (s *StoreSuite) TestSavedLoginKeepsItsBytesInTheFileFallback() {
	s.fake.setErr = errors.New("no secret service")
	s.Require().NoError(os.WriteFile(s.file(), []byte(savedFull), 0o600))
	got, err := s.store().Load()
	s.Require().NoError(err)

	_, err = s.storeSavedAt(got.SavedAt).Save(got)
	s.Require().NoError(err)
	data, err := os.ReadFile(s.file())
	s.Require().NoError(err)
	s.Equal(savedFull, string(data))
}

func TestWireFormIsTheSavedForm(t *testing.T) {
	cred, err := decode([]byte(savedFull))
	require.NoError(t, err)

	data, err := json.Marshal(cred.wire())
	require.NoError(t, err)
	require.JSONEq(t, savedFull, string(data))
	require.Equal(t, savedFull, string(data))
}

func TestEncodingACredentialDirectlyHidesTheToken(t *testing.T) {
	cred, err := decode([]byte(savedFull))
	require.NoError(t, err)

	data, err := json.Marshal(cred)
	require.NoError(t, err)
	require.NotContains(t, string(data), "fixture-token-abc")
	require.Contains(t, string(data), secretPlaceholder)
	require.Contains(t, string(data), `"gatewayUrl":"https://gateway.example:8443"`)
}

func TestDecodeRejectsABadSavedLogin(t *testing.T) {
	for _, data := range []string{
		``, `null`, `[]`, `{"gatewayUrl":1,"token":"t"}`, `{"gatewayUrl":"https://g","token":""}`,
		`{"gatewayUrl":"","token":"t","expiresAt":"2030-01-02T03:04:05Z"}`,
	} {
		_, err := decode([]byte(data))
		require.ErrorIs(t, err, errUnreadable, data)
	}
}
