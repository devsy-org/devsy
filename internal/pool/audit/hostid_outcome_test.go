//go:build !windows

package audit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	hostIDFile  = "host-id"
	knownHostID = "h_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	readBit     = os.FileMode(0o400)
	untouched   = "the linked tree must stay untouched"
)

func (s *StoreSuite) TestHostIDMissingFileIsCreatedAndNotReportedAsRepaired() {
	path := filepath.Join(s.T().TempDir(), hostIDFile)

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().NoError(err)
	s.False(repaired)
	s.Regexp(hostIDPattern, id)
	data, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	s.Equal(id+"\n", string(data))
}

func (s *StoreSuite) TestHostIDExistingIDIsReturnedWithoutRepair() {
	path := filepath.Join(s.T().TempDir(), hostIDFile)
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().NoError(err)
	s.False(repaired)
	s.Equal(knownHostID, id)
}

func (s *StoreSuite) TestHostIDExistingIDIsNotReturnedWhenItsDirectoryCannotBeSynced() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, hostIDFile)
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))
	calls := failSyncOnce(s.T())

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().ErrorContains(err, "sync host id directory")
	s.Require().ErrorContains(err, "injected sync failure")
	s.Empty(id)
	s.False(repaired)
	s.Equal([]string{dir}, *calls)
	data, readErr := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(readErr)
	s.Equal(knownHostID+"\n", string(data))
}

func (s *StoreSuite) TestHostIDRepairPublishFailureKeepsThePartialFileAndLeavesNoTemporaryFile() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, hostIDFile)
	s.Require().NoError(os.WriteFile(path, []byte("h_01ARZ"), fileMode))
	orig := renameFunc
	s.T().Cleanup(func() { renameFunc = orig })
	renameFunc = func(string, string) error { return errors.New("injected rename failure") }

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().ErrorContains(err, "publish host id file")
	s.Require().ErrorContains(err, "injected rename failure")
	s.Empty(id)
	s.False(repaired)
	data, readErr := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(readErr)
	s.Equal("h_01ARZ", string(data))
	names := dirNames(s, dir)
	s.ElementsMatch([]string{hostIDFile, hostIDFile + hostIDLockSuffix}, names)
}

func (s *StoreSuite) TestHostIDUnreadableFileIsAnErrorAndStaysUntouched() {
	if os.Geteuid() == 0 {
		s.T().Skip("root can read any file")
	}
	path := filepath.Join(s.T().TempDir(), hostIDFile)
	s.Require().NoError(os.WriteFile(path, []byte(knownHostID+"\n"), fileMode))
	s.Require().NoError(os.Chmod(path, 0o000))
	s.T().Cleanup(func() { _ = os.Chmod(path, fileMode) })

	id, repaired, err := loadOrCreateHostID(path)

	s.Require().ErrorIs(err, fs.ErrPermission)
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
	s.Require().ErrorContains(checkRegular(link), "not a regular file")
	s.Require().ErrorContains(checkRegular(dir), "not a regular file")
	relative := filepath.Join(dir, "relative")
	s.Require().NoError(os.Symlink("regular", relative))
	s.Require().ErrorContains(checkRegular(relative), "not a regular file")
	s.ErrorContains(checkRegular(dir+string(filepath.Separator)), "not a regular file")
}

// linkedParentDotDot builds root/link -> root/real/sub, with a directory at
// root/real/host-id and nothing at root/host-id. The path root/link/../host-id
// names root/real/host-id for the OS but root/host-id when cleaned by text.
func (s *StoreSuite) linkedParentDotDot() (root, path string) {
	root = s.T().TempDir()
	s.Require().NoError(os.MkdirAll(filepath.Join(root, "real", "sub"), dirMode))
	s.Require().NoError(os.Mkdir(filepath.Join(root, "real", hostIDFile), dirMode))
	s.Require().NoError(os.Symlink(filepath.Join(root, "real", "sub"), filepath.Join(root, "link")))
	sep := string(filepath.Separator)
	return root, root + sep + "link" + sep + ".." + sep + hostIDFile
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

func (s *StoreSuite) TestHostIDChecksAndPublishesAtTheCleanedPath() {
	root, path := s.linkedParentDotDot()
	realBefore := dirNames(s, filepath.Join(root, "real"))
	subBefore := dirNames(s, filepath.Join(root, "real", "sub"))

	id, err := LoadOrCreateHostID(path)

	s.Require().NoError(err)
	s.Regexp(hostIDPattern, id)
	data, readErr := os.ReadFile(filepath.Clean(filepath.Join(root, hostIDFile)))
	s.Require().NoError(readErr)
	s.Equal(id+"\n", string(data))
	s.FileExists(filepath.Join(root, "host-id"+hostIDLockSuffix))
	s.Equal(realBefore, dirNames(s, filepath.Join(root, "real")), untouched)
	s.Equal(subBefore, dirNames(s, filepath.Join(root, "real", "sub")), untouched)
	again, err := LoadOrCreateHostID(path)
	s.Require().NoError(err)
	s.Equal(id, again)
}

func (s *StoreSuite) TestHostIDRefusesAPathThatNamesNoFileWithoutCreatingALock() {
	dir := s.T().TempDir()
	s.T().Chdir(dir)
	sep := string(filepath.Separator)

	paths := []string{
		"", ".", "..", "sub" + sep + "..", "missing" + sep + ".",
		"subdir" + sep, dir + sep, sep + "..",
	}
	for _, path := range paths {
		_, err := LoadOrCreateHostID(path)

		s.Require().ErrorIs(err, errHostIDNotAFile, "%q", path)
	}
	s.Empty(dirNames(s, dir), "no lock file may be created")
	s.NoFileExists(dir + hostIDLockSuffix)
}

func (s *StoreSuite) TestHostIDRefusesALockNameWithoutCreatingALockFile() {
	dir := s.T().TempDir()

	for _, name := range []string{"host-id" + hostIDLockSuffix, hostIDLockSuffix} {
		_, err := LoadOrCreateHostID(filepath.Join(dir, name))

		s.Require().ErrorIs(err, errReservedHostIDName, name)
	}
	s.Empty(dirNames(s, dir), "no lock file may be created")
}

func (s *StoreSuite) TestHostIDRefusesAnEntryAtTheCleanedPathNotTheLinkedOne() {
	root, path := s.linkedParentDotDot()
	s.Require().NoError(os.Mkdir(filepath.Join(root, hostIDFile), dirMode))
	realBefore := dirNames(s, filepath.Join(root, "real"))
	subBefore := dirNames(s, filepath.Join(root, "real", "sub"))

	_, err := LoadOrCreateHostID(path)

	s.Require().ErrorContains(err, "not a regular file: "+filepath.Join(root, hostIDFile))
	s.Equal(realBefore, dirNames(s, filepath.Join(root, "real")), untouched)
	s.Equal(subBefore, dirNames(s, filepath.Join(root, "real", "sub")), untouched)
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

	s.Require().ErrorIs(err, fs.ErrPermission)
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
