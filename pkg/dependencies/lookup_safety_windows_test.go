package dependencies

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"golang.org/x/sys/windows"
)

// These tests call the native inspector on this machine's disks. They run on
// Windows only. The shared walk tests cover the same rules with synthetic handles.
type lookupNativeSuite struct {
	suite.Suite
	root string
}

func TestLookupNativeWindows(t *testing.T) { suite.Run(t, new(lookupNativeSuite)) }

func (s *lookupNativeSuite) SetupTest() {
	root, err := filepath.EvalSymlinks(s.T().TempDir())
	s.Require().NoError(err)
	s.root = root
}

func (s *lookupNativeSuite) TestTheOpenKeepsItsMetadataOnlyFlags() {
	const options uint32 = windowsLookupOptions
	s.NotZero(options&windows.FILE_OPEN_REPARSE_POINT, "a link must be opened, not followed")
	s.NotZero(options&windows.FILE_OPEN_NO_RECALL, "inspection must not download a placeholder")
	s.NotZero(options & windows.FILE_SYNCHRONOUS_IO_NONALERT)
	s.Zero(options&windows.FILE_DIRECTORY_FILE, "the flag fails on a volume root with NO_RECALL")
	s.Equal(
		uint32(windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE),
		uint32(windowsLookupAccess),
		"the open must not ask for data or write access",
	)
}

func (s *lookupNativeSuite) TestARealExecutableIsFoundAndKeepsItsIdentity() {
	path := s.write(filepath.Join(s.root, "bin", "docker.exe"))
	environment := s.environment(filepath.Dir(path))

	first, err := environment.Lookup(context.Background(), LookupRequest{Command: testDocker})
	s.Require().NoError(err)
	second, err := environment.Lookup(context.Background(), LookupRequest{Command: testDocker})
	s.Require().NoError(err)

	s.Require().Len(first.Candidates, 1)
	s.Equal(FileExecutable, first.Candidates[0].State)
	s.True(
		strings.EqualFold(path, first.Candidates[0].ResolvedPath),
		first.Candidates[0].ResolvedPath,
	)
	s.Empty(first.ReasonCode)
	s.Require().NotNil(first.Candidates[0].Identity)
	s.Require().Len(second.Candidates, 1)
	s.True(first.Candidates[0].Identity.SameFile(second.Candidates[0].Identity))
}

func (s *lookupNativeSuite) TestCaseAliasesOfOneDirectoryGiveOneCandidate() {
	directory := filepath.Dir(s.write(filepath.Join(s.root, "bin", "docker.exe")))
	environment := s.environment(strings.ToUpper(directory) + ";" + directory)

	result, err := environment.Lookup(context.Background(), LookupRequest{Command: testDocker})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
}

func (s *lookupNativeSuite) TestAMissingFileLeavesNoCandidate() {
	directory := filepath.Join(s.root, "bin")
	s.Require().NoError(os.MkdirAll(directory, 0o700))

	result, err := s.environment(directory).Lookup(
		context.Background(), LookupRequest{Command: testDocker})

	s.Require().NoError(err)
	s.Empty(result.Candidates)
	s.Equal(LookupMissing, result.ReasonCode)
}

func (s *lookupNativeSuite) TestAMissingDirectoryInThePathIsMissing() {
	s.Require().NoError(os.MkdirAll(filepath.Join(s.root, "bin"), 0o700))

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command:           testDocker,
		ReviewedLocations: []string{filepath.Join(s.root, "bin", "absent", "docker.exe")},
	})

	s.Require().NoError(err)
	s.Empty(result.Candidates)
	s.Equal(LookupMissing, result.ReasonCode)
}

func (s *lookupNativeSuite) TestTheVolumeRootItselfIsInspectedNotDeferred() {
	volume := filepath.VolumeName(s.root) + `\`

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{volume},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileNonregular, result.Candidates[0].State)
}

func (s *lookupNativeSuite) TestOnlyDefiniteOpenStatusesAreMissingOrInaccessible() {
	for name, want := range map[string]struct {
		err   error
		state FileState
	}{
		"name not found":      {windows.STATUS_OBJECT_NAME_NOT_FOUND, FileMissing},
		"path not found":      {windows.STATUS_OBJECT_PATH_NOT_FOUND, FileMissing},
		"not a directory":     {windows.STATUS_NOT_A_DIRECTORY, FileMissing},
		"win32 file":          {windows.ERROR_FILE_NOT_FOUND, FileMissing},
		"win32 path":          {windows.ERROR_PATH_NOT_FOUND, FileMissing},
		"access denied":       {windows.STATUS_ACCESS_DENIED, FileInaccessible},
		"win32 access denied": {windows.ERROR_ACCESS_DENIED, FileInaccessible},
		"sharing violation":   {windows.STATUS_SHARING_VIOLATION, FileDeferred},
		"win32 sharing":       {windows.ERROR_SHARING_VIOLATION, FileDeferred},
		"bad network path":    {windows.STATUS_BAD_NETWORK_PATH, FileDeferred},
		"win32 network path":  {windows.ERROR_BAD_NETPATH, FileDeferred},
		"invalid parameter":   {windows.STATUS_INVALID_PARAMETER, FileDeferred},
		"unclassified":        {errors.New("unexpected"), FileDeferred},
	} {
		s.Equal(want.state, fileErrorState(openError(want.err), false), name)
	}
}

func (s *lookupNativeSuite) TestFileKindsGetTheirOwnState() {
	plain := s.write(filepath.Join(s.root, "plain", "docker.txt"))
	directory := filepath.Join(s.root, "dir", "docker.exe")
	s.Require().NoError(os.MkdirAll(directory, 0o700))
	for name, want := range map[string]struct {
		path  string
		state FileState
	}{
		"no invocation suffix": {plain, FileNonexecutable},
		"directory":            {directory, FileNonregular},
	} {
		result, err := s.environment("").Lookup(context.Background(), LookupRequest{
			Command: testDocker, ReviewedLocations: []string{want.path},
		})

		s.Require().NoError(err, name)
		s.Require().Len(result.Candidates, 1, name)
		s.Equal(want.state, result.Candidates[0].State, name)
	}
}

func (s *lookupNativeSuite) TestALinkedDirectoryIsDeferredNotFollowed() {
	target := filepath.Dir(s.write(filepath.Join(s.root, "real", "docker.exe")))
	link := filepath.Join(s.root, "link")
	if err := os.Symlink(target, link); err != nil {
		s.T().Skipf("symbolic links are not available here: %v", err)
	}

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{filepath.Join(link, "docker.exe")},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.True(result.Candidates[0].IsSymlink)
	s.Nil(result.Candidates[0].Identity)
	s.Equal(LookupInspectionDeferred, result.ReasonCode)
}

func (s *lookupNativeSuite) TestAJunctionIsDeferredNotFollowed() {
	target := filepath.Dir(s.write(filepath.Join(s.root, "real", "docker.exe")))
	junction := filepath.Join(s.root, "junction")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput()
	if err != nil {
		s.T().Skipf("junctions are not available here: %v: %s", err, out)
	}

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{filepath.Join(junction, "docker.exe")},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.True(result.Candidates[0].IsSymlink)
	s.Nil(result.Candidates[0].Identity)
}

func (s *lookupNativeSuite) TestALinkedFinalFileIsDeferredNotFollowed() {
	tool := s.write(filepath.Join(s.root, "real", "tool.exe"))
	link := filepath.Join(s.root, "bin", "docker.exe")
	s.Require().NoError(os.MkdirAll(filepath.Dir(link), 0o700))
	if err := os.Symlink(tool, link); err != nil {
		s.T().Skipf("symbolic links are not available here: %v", err)
	}

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{link},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.True(result.Candidates[0].IsSymlink)
	s.Nil(result.Candidates[0].Identity)
}

func (s *lookupNativeSuite) TestAShortProgramFilesNameResolvesToTheLongSpelling() {
	programFiles := os.Getenv("ProgramFiles")
	if programFiles == "" {
		s.T().Skip("ProgramFiles is not set")
	}
	short := s.shortPath(programFiles)
	if !strings.EqualFold(filepath.Base(short), "PROGRA~1") {
		s.T().Skipf("no PROGRA~1 short name here: %s", short)
	}
	lexical := filepath.Join(short, "Common Files")

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{lexical},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	candidate := result.Candidates[0]
	s.Equal(lexical, candidate.LexicalPath)
	s.Equal(FileNonregular, candidate.State)
	s.True(
		strings.EqualFold(filepath.Join(programFiles, "Common Files"), candidate.ResolvedPath),
		candidate.ResolvedPath,
	)
}

func (s *lookupNativeSuite) TestAShortTemporaryPathIsInspectedAndResolved() {
	long := s.write(filepath.Join(s.root, "Long Directory Name", "docker.exe"))
	short := s.shortFile(long)
	environment := s.environment("")

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{short},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	candidate := result.Candidates[0]
	s.Equal(short, candidate.LexicalPath)
	s.Equal(FileExecutable, candidate.State)
	s.True(strings.EqualFold(long, candidate.ResolvedPath), candidate.ResolvedPath)
	s.Require().NotNil(candidate.Identity)
}

func (s *lookupNativeSuite) TestAReparsePointUnderAShortNameIsDeferred() {
	target := filepath.Dir(s.write(filepath.Join(s.root, "real", "docker.exe")))
	junction := filepath.Join(s.root, "Long Junction Name")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput()
	if err != nil {
		s.T().Skipf("junctions are not available here: %v: %s", err, out)
	}
	short := s.shortFile(filepath.Join(junction, "docker.exe"))

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{short},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.True(result.Candidates[0].IsSymlink)
	s.Nil(result.Candidates[0].Identity)
}

func (s *lookupNativeSuite) TestAShortNameThatDoesNotExistIsMissing() {
	long := s.write(filepath.Join(s.root, "Long Directory Name", "docker.exe"))
	short := s.shortFile(long)
	volume := filepath.VolumeName(s.root) + `\`

	for name, path := range map[string]string{
		"absent short name in a real directory": filepath.Join(filepath.Dir(short), "ZZZZZZ~1.EXE"),
		"absent short directory":                filepath.Join(volume, "ZZZZZZ~1", "docker.exe"),
	} {
		result, err := s.environment("").Lookup(context.Background(), LookupRequest{
			Command: testDocker, ReviewedLocations: []string{path},
		})

		s.Require().NoError(err, name)
		s.Empty(result.Candidates, name)
		s.Equal(LookupMissing, result.ReasonCode, name)
	}
}

func (s *lookupNativeSuite) TestAShortSpelledLauncherRootMatchesTheRealLongPath() {
	shim := s.write(filepath.Join(s.root, "Long Scoop Root", "shims", "docker.exe"))
	short := s.shortFile(filepath.Dir(filepath.Dir(shim)))
	environment, err := NewLookupEnvironment(map[string]string{"SCOOP": short}, s.root)
	s.Require().NoError(err)

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{shim},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.True(result.Candidates[0].Launcher)
}

func (s *lookupNativeSuite) TestAShortSpelledLauncherRootThatIsNotThereIsIgnored() {
	shim := s.write(filepath.Join(s.root, "Long Scoop Root", "shims", "docker.exe"))
	short := filepath.Join(filepath.VolumeName(s.root)+`\`, "ZZZZZZ~1", "scoop")
	environment, err := NewLookupEnvironment(map[string]string{"SCOOP": short}, s.root)
	s.Require().NoError(err)

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{shim},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.False(result.Candidates[0].Launcher)
}

func (s *lookupNativeSuite) TestAFileInTheMiddleOfThePathIsMissing() {
	file := s.write(filepath.Join(s.root, "plain", "file"))

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{filepath.Join(file, "docker.exe")},
	})

	s.Require().NoError(err)
	s.Empty(result.Candidates)
	s.Equal(LookupMissing, result.ReasonCode)
}

func (s *lookupNativeSuite) TestATrailingSeparatorNeverYieldsAnExecutable() {
	path := s.write(filepath.Join(s.root, "bin", "docker.exe"))

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{path + `\`},
	})

	s.Require().NoError(err)
	for _, candidate := range result.Candidates {
		s.NotEqual(FileExecutable, candidate.State)
	}
}

func (s *lookupNativeSuite) TestTheSystemCommandInterpreterIsFoundOnTheDiskVolume() {
	root := os.Getenv("SystemRoot")
	if root == "" {
		s.T().Skip("SystemRoot is not set")
	}
	cmd := filepath.Join(root, "System32", "cmd.exe")

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command: "cmd", ReviewedLocations: []string{cmd},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.NotNil(result.Candidates[0].Identity)
}

func (s *lookupNativeSuite) TestAVerbatimLocationIsDeferredWithoutOpeningIt() {
	root := os.Getenv("SystemRoot")
	if root == "" {
		s.T().Skip("SystemRoot is not set")
	}

	result, err := s.environment("").Lookup(context.Background(), LookupRequest{
		Command:           "cmd",
		ReviewedLocations: []string{`\\?\` + filepath.Join(root, "System32", "cmd.exe")},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.Nil(result.Candidates[0].Identity)
}

func (s *lookupNativeSuite) TestACanceledContextStopsBeforeAnyMetadata() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.environment(s.root).Lookup(ctx, LookupRequest{Command: testDocker})

	s.Require().ErrorIs(err, context.Canceled)
}

// shortFile returns the 8.3 spelling of an existing path, and skips the test
// on a volume that does not make short names.
func (s *lookupNativeSuite) shortFile(path string) string {
	short := s.shortPath(path)
	if !strings.Contains(short, "~") {
		s.T().Skipf("this volume has no short names: %s", short)
	}
	return short
}

func (s *lookupNativeSuite) shortPath(path string) string {
	pointer, err := windows.UTF16PtrFromString(path)
	s.Require().NoError(err)
	size, err := windows.GetShortPathName(pointer, nil, 0)
	s.Require().NoError(err)
	buffer := make([]uint16, size)
	size, err = windows.GetShortPathName(pointer, &buffer[0], size)
	s.Require().NoError(err)
	return windows.UTF16ToString(buffer[:size])
}

func (s *lookupNativeSuite) write(path string) string {
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	s.Require().NoError(os.WriteFile(path, []byte("data"), 0o600))
	return path
}

func (s *lookupNativeSuite) environment(path string) LookupEnvironment {
	environment, err := NewLookupEnvironment(map[string]string{envPath: path}, s.root)
	s.Require().NoError(err)
	return environment
}
