package credstore

import (
	"errors"
	"os"
	"runtime"
)

func (s *StoreSuite) TestLoadAllIsEmptyWhenNothingIsStored() {
	stored := s.store().LoadAll()

	s.Empty(stored.Logins)
	s.False(stored.Unreadable)
	s.False(stored.KeychainUnreadable)
}

func (s *StoreSuite) TestLoadAllReturnsTheKeychainAndTheFileLoginTogether() {
	s.fake.value, s.fake.has = s.entry("keychain-token", "2021-01-01T00:00:00Z"), true
	s.Require().
		NoError(os.WriteFile(s.file(), []byte(s.entry("file-token", "2020-01-01T00:00:00Z")), 0o600))

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 2)
	s.Equal("keychain-token", stored.Logins[0].Token.Reveal())
	s.Equal("file-token", stored.Logins[1].Token.Reveal())
	s.False(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllListsAnIdenticalLoginOnce() {
	entry := s.entry("same-token", "2021-01-01T00:00:00Z")
	s.fake.value, s.fake.has = entry, true
	s.Require().NoError(os.WriteFile(s.file(), []byte(entry), 0o600))

	s.Len(s.store().LoadAll().Logins, 1)
}

func (s *StoreSuite) TestLoadAllKeepsAFileLoginBehindAnUnparsableKeychainEntry() {
	s.fake.value, s.fake.has = "not json", true
	s.Require().
		NoError(os.WriteFile(s.file(), []byte(s.entry("file-token", "2021-01-01T00:00:00Z")), 0o600))

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 1)
	s.Equal("file-token", stored.Logins[0].Token.Reveal())
	s.True(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllKeepsAFileLoginBehindANewerKeychainEntryWithABadOrgID() {
	s.fake.value, s.fake.has = s.badOrgEntry("2022-01-01T00:00:00Z"), true
	s.Require().
		NoError(os.WriteFile(s.file(), []byte(s.entry("file-token", "2021-01-01T00:00:00Z")), 0o600))

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 1)
	s.Equal("file-token", stored.Logins[0].Token.Reveal())
	s.True(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllKeepsAKeychainLoginBehindAnUnreadableFile() {
	s.fake.value, s.fake.has = s.entry("keychain-token", "2021-01-01T00:00:00Z"), true
	s.Require().NoError(os.WriteFile(s.file(), []byte("not json"), 0o600))

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 1)
	s.Equal("keychain-token", stored.Logins[0].Token.Reveal())
	s.True(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllReportsALockedKeychainAndStillReturnsTheFileLogin() {
	s.fake.getErr = errors.New("locked")
	s.Require().
		NoError(os.WriteFile(s.file(), []byte(s.entry("file-token", "2021-01-01T00:00:00Z")), 0o600))

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 1)
	s.True(stored.KeychainUnreadable)
	s.False(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllReportsALockedKeychainWithNoFile() {
	s.fake.getErr = errors.New("locked")

	stored := s.store().LoadAll()

	s.Empty(stored.Logins)
	s.True(stored.KeychainUnreadable)
}

func (s *StoreSuite) TestLoadAllTreatsALooseFileAsUnreadable() {
	if runtime.GOOS == goosWindows {
		s.T().Skip("file modes are not checked on Windows")
	}
	s.writeCredentialFile(looseMode)

	stored := s.store().LoadAll()

	s.Empty(stored.Logins)
	s.True(stored.Unreadable)
}

func (s *StoreSuite) TestLoadAllNeverCarriesATokenInItsPrintedForm() {
	s.fake.value, s.fake.has = s.entry(canary, "2021-01-01T00:00:00Z"), true

	stored := s.store().LoadAll()

	s.Require().Len(stored.Logins, 1)
	s.NotContains(stored.Logins[0].String(), canary)
}
