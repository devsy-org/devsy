//go:build !windows

package audit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	knownHostID = "h_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	readBit     = os.FileMode(0o400)
)

func (s *StoreSuite) TestHostIDMissingFileIsCreatedAndNotReportedAsRepaired() {
	path := filepath.Join(s.T().TempDir(), "host-id")

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().NoError(err)
	s.False(repaired)
	s.Regexp(hostIDPattern, id)
	data, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	s.Equal(id+"\n", string(data))
}

func (s *StoreSuite) TestHostIDExistingIDIsReturnedWithoutRepair() {
	path := filepath.Join(s.T().TempDir(), "host-id")
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().NoError(err)
	s.False(repaired)
	s.Equal(knownHostID, id)
}

func (s *StoreSuite) TestHostIDExistingIDIsNotReturnedWhenItsDirectoryCannotBeSynced() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, "host-id")
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))
	calls := failSyncOnce(s.T())

	id, repaired, err := loadOrCreateHostID(path)

	s.ErrorContains(err, "sync host id directory")
	s.ErrorContains(err, "injected sync failure")
	s.Empty(id)
	s.False(repaired)
	s.Equal([]string{dir}, *calls)
	data, readErr := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(readErr)
	s.Equal(knownHostID+"\n", string(data))
}

func (s *StoreSuite) TestHostIDRepairPublishFailureKeepsThePartialFileAndLeavesNoTemporaryFile() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, "host-id")
	s.Require().NoError(os.WriteFile(path, []byte("h_01ARZ"), fileMode))
	orig := renameFunc
	s.T().Cleanup(func() { renameFunc = orig })
	renameFunc = func(string, string) error { return errors.New("injected rename failure") }

	id, repaired, err := loadOrCreateHostID(path)

	s.ErrorContains(err, "publish host id file")
	s.ErrorContains(err, "injected rename failure")
	s.Empty(id)
	s.False(repaired)
	data, readErr := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(readErr)
	s.Equal("h_01ARZ", string(data))
	names := dirNames(s, dir)
	s.ElementsMatch([]string{"host-id", "host-id" + hostIDLockSuffix}, names)
}

func (s *StoreSuite) TestHostIDUnreadableFileIsAnErrorAndStaysUntouched() {
	if os.Geteuid() == 0 {
		s.T().Skip("root can read any file")
	}
	path := filepath.Join(s.T().TempDir(), "host-id")
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))
	s.Require().NoError(os.Chmod(path, 0o000))
	s.T().Cleanup(func() { _ = os.Chmod(path, fileMode) })

	id, repaired, err := loadOrCreateHostID(path)

	s.ErrorIs(err, fs.ErrPermission)
	s.Empty(id)
	s.False(repaired)
	s.Require().NoError(os.Chmod(path, fileMode))
	data, readErr := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(readErr)
	s.Equal(knownHostID+"\n", string(data))
}

func (s *StoreSuite) TestCheckRegularOutcomes() {
	dir := s.T().TempDir()
	regular := filepath.Join(dir, "regular")
	s.Require().NoError(os.WriteFile(regular, []byte("x"), fileMode))
	link := filepath.Join(dir, "link")
	s.Require().NoError(os.Symlink(regular, link))

	s.NoError(checkRegular(regular))
	s.NoError(checkRegular(filepath.Join(dir, "missing")))
	s.NoError(checkRegular(filepath.Join(dir, "missing-dir", "file")))
	s.ErrorContains(checkRegular(link), "not a regular file")
	s.ErrorContains(checkRegular(dir), "not a regular file")
	relative := filepath.Join(dir, "relative")
	s.Require().NoError(os.Symlink("regular", relative))
	s.ErrorContains(checkRegular(relative), "not a regular file")
	s.ErrorContains(checkRegular(dir+string(filepath.Separator)), "not a regular file")
}

// linkedParentDotDot builds root/link -> root/real/sub, with a directory at
// root/real/host-id and nothing at root/host-id. The path root/link/../host-id
// names root/real/host-id for the OS but root/host-id when cleaned by text.
func (s *StoreSuite) linkedParentDotDot() (root, path string) {
	root = s.T().TempDir()
	s.Require().NoError(os.MkdirAll(filepath.Join(root, "real", "sub"), dirMode))
	s.Require().NoError(os.Mkdir(filepath.Join(root, "real", "host-id"), dirMode))
	s.Require().NoError(os.Symlink(filepath.Join(root, "real", "sub"), filepath.Join(root, "link")))
	sep := string(filepath.Separator)
	return root, root + sep + "link" + sep + ".." + sep + "host-id"
}

func (s *StoreSuite) TestCheckRegularResolvesDotDotAfterASymlinkLikeTheOS() {
	_, path := s.linkedParentDotDot()

	s.ErrorContains(checkRegular(path), "not a regular file")
}

func (s *StoreSuite) TestCheckRegularDoesNotNeedToReadTheDirectory() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, "file")
	s.Require().NoError(os.WriteFile(path, []byte("x"), fileMode))
	s.Require().NoError(os.Chmod(dir, dirMode&^readBit))
	s.T().Cleanup(func() { _ = os.Chmod(dir, dirMode) })

	s.NoError(checkRegular(path))
	s.NoError(checkRegular(filepath.Join(dir, "missing")))
}

func (s *StoreSuite) TestHostIDResolvesDotDotAfterASymlinkLikeTheOS() {
	root, path := s.linkedParentDotDot()

	_, err := LoadOrCreateHostID(path)

	s.ErrorContains(err, "not a regular file")
	_, statErr := os.Lstat(filepath.Join(root, "host-id"))
	s.ErrorIs(statErr, fs.ErrNotExist, "nothing may be published at the cleaned path")
}

func (s *StoreSuite) TestCheckRegularReportsAnUnsearchableDirectory() {
	if os.Geteuid() == 0 {
		s.T().Skip("root can search any directory")
	}
	dir := s.T().TempDir()
	path := filepath.Join(dir, "file")
	s.Require().NoError(os.WriteFile(path, []byte("x"), fileMode))
	s.Require().NoError(os.Chmod(dir, 0o000))
	s.T().Cleanup(func() { _ = os.Chmod(dir, dirMode) })

	err := checkRegular(path)

	s.ErrorIs(err, fs.ErrPermission)
	s.ErrorContains(err, "stat audit file")
}

func dirNames(s *StoreSuite, dir string) []string {
	entries, err := os.ReadDir(dir)
	s.Require().NoError(err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}
