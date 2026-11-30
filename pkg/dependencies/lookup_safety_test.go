package dependencies

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

const (
	walkLocalVolume = `\Device\HarddiskVolume7`
	walkSafeFile    = `C:\safe\bin\docker.exe`
	walkStat        = "stat"
	walkSteps       = 9
	walkOpen        = "open"
	walkDrive       = "drive"
	walkShareExe    = `\\server\share\docker.exe`
	walkPipeDocker  = `\\.\pipe\docker`
)

func (s *lookupModelSuite) walkSpy() *lookupMetadataSpy {
	return &lookupMetadataSpy{t: s.T(), target: walkLocalVolume}
}

func (s *lookupModelSuite) TestWindowsWalkRefusesUnsafePathsBeforeAnyMetadata() {
	for _, path := range []string{
		walkShareExe, `\\?\UNC\server\share\docker.exe`,
		walkPipeDocker, `\\?\C:\docker.exe`, `\??\C:\docker.exe`,
		`C:docker.exe`, `\docker.exe`, `C:\safe\..\docker.exe`,
		`C:\safe\docker.exe:stream`, `C:\safe\NUL.exe`, `C:\safe\COM1`, `C:\safe\trailing.`, `C:\safe\trailing `,
		`C:\safe\docker.exe\`, `C:\safe\bin/`, `C:\safe\a*b.exe`, `C:\safe\a?b.exe`,
		"C:\\safe\\a\x00b.exe", "C:\\safe\\a\x1fb.exe", `C:`, "",
		`C:\safe\` + strings.Repeat("a", 256) + `.exe`, `C:\` + strings.Repeat(`a\`, 20000) + `x`,
	} {
		spy := &lookupMetadataSpy{t: s.T(), forbidCalls: true}

		observed, err := inspectWindowsLookup(context.Background(), path, spy)

		s.Require().ErrorIs(err, errLookupDeferred, path)
		s.Nil(observed.info, path)
		s.Empty(spy.calls, path)
	}
}

func (s *lookupModelSuite) TestWindowsWalkRefusesMappedAndNonDiskVolumesBeforeOpening() {
	for _, target := range []string{
		`\Device\Mup\server\share`, `\??\UNC\server\share`, `\??\C:\alias`,
		`\Device\HarddiskVolume1\alias`, `\Device\CdRom0`, `\Device\HarddiskVolume`, "",
	} {
		spy := &lookupMetadataSpy{t: s.T(), target: target}

		_, err := inspectWindowsLookup(context.Background(), `Z:\bin\docker.exe`, spy)

		s.Require().ErrorIs(err, errLookupDeferred, target)
		s.Equal([]string{"drive Z:"}, spy.calls, target)
	}
}

func (s *lookupModelSuite) TestWindowsWalkStopsAtAReparsePointWithoutOpeningBelowIt() {
	for _, at := range []uintptr{1, 2, 3, 4} {
		spy := s.walkSpy()
		spy.reparseAt = at

		observed, err := inspectWindowsLookup(context.Background(), `C:\safe\link\docker.exe`, spy)

		s.Require().ErrorIs(err, errLookupDeferred, at)
		s.True(observed.symlink, at)
		s.Nil(observed.info, at)
		s.Empty(observed.resolved, at)
		s.Equal(at, spy.opens, at)
		s.Empty(spy.live, at)
	}
}

func (s *lookupModelSuite) TestWindowsWalkIdentifiesTheFileFromTheLastHandle() {
	spy := s.walkSpy()

	observed, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().NoError(err)
	s.Same(spy.lastInfo, observed.info)
	s.Equal(walkSafeFile, observed.resolved)
	s.False(observed.symlink)
	s.Equal(uintptr(4), spy.opens)
	s.Empty(spy.live)
	s.Equal([]string{
		"drive C:", `open \Device\HarddiskVolume7\`, walkStat, "open safe", walkStat,
		"open bin", walkStat, "open docker.exe", walkStat,
	}, spy.calls)
}

func (s *lookupModelSuite) TestWindowsWalkClosesEveryHandleOnFailure() {
	for _, failure := range []string{walkOpen, walkStat} {
		for failAt := 1; failAt <= 4; failAt++ {
			name := fmt.Sprintf("%s %d", failure, failAt)
			spy := s.walkSpy()
			spy.failure, spy.failAt = failure, failAt

			_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

			s.Require().Error(err, name)
			s.Empty(spy.live, name)
		}
	}
	spy := s.walkSpy()
	spy.fileAt = 2

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().Error(err)
	s.Empty(spy.live)
}

func (s *lookupModelSuite) TestWindowsWalkDefersWhenTheDriveCannotBeResolved() {
	spy := s.walkSpy()
	spy.failure = walkDrive

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().ErrorIs(err, errLookupDeferred)
	s.Equal([]string{"drive C:"}, spy.calls)
}

func (s *lookupModelSuite) TestWindowsWalkRefusesAFileWhereADirectoryIsExpected() {
	for _, fileAt := range []uintptr{1, 2, 3} {
		spy := s.walkSpy()
		spy.fileAt = fileAt

		_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

		s.Require().ErrorIs(err, fs.ErrNotExist, fileAt)
		s.Require().NotErrorIs(err, errLookupDeferred, fileAt)
		s.Empty(spy.live, fileAt)
		s.Len(spy.parents, int(fileAt), fileAt)
	}
}

func (s *lookupModelSuite) TestWindowsWalkNeverCallsAMissingVolumeRootMissing() {
	spy := s.walkSpy()
	spy.failure, spy.failAt, spy.openFailure = walkOpen, 1, fs.ErrNotExist

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().ErrorIs(err, errLookupDeferred)
	s.Empty(spy.live)
}

func (s *lookupModelSuite) TestWindowsWalkKeepsDefiniteOpenResultsBelowTheRoot() {
	for name, failure := range map[string]error{
		"not found": fs.ErrNotExist, "access denied": fs.ErrPermission,
	} {
		spy := s.walkSpy()
		spy.failure, spy.failAt, spy.openFailure = walkOpen, 2, failure

		_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

		s.Require().ErrorIs(err, failure, name)
		s.Require().NotErrorIs(err, errLookupDeferred, name)
		s.Empty(spy.live, name)
	}
}

func (s *lookupModelSuite) TestWindowsWalkOpensEachChildFromThePreviousHandle() {
	spy := s.walkSpy()

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().NoError(err)
	s.Equal([]uintptr{0, 1, 2, 3}, spy.parents)
}

func (s *lookupModelSuite) TestWindowsWalkStopsWhenCanceledWhileClosingAParent() {
	for closeAt := 1; closeAt <= 3; closeAt++ {
		ctx, cancel := context.WithCancel(context.Background())
		spy := s.walkSpy()
		closes := 0
		spy.onClose = func() {
			closes++
			if closes == closeAt {
				cancel()
			}
		}

		_, err := inspectWindowsLookup(ctx, walkSafeFile, spy)
		cancel()

		s.Require().ErrorIs(err, context.Canceled, closeAt)
		s.Empty(spy.live, closeAt)
		s.Len(spy.parents, closeAt+1, closeAt)
	}
}

func (s *lookupModelSuite) TestWindowsWalkStepsRefuseACanceledContextBeforeCalling() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	spy := &lookupMetadataSpy{t: s.T(), forbidCalls: true}

	_, inspectErr := inspectWindowsLookup(ctx, walkSafeFile, spy)
	_, openErr := openWindowsLookup(ctx, windowsLookupOpen{name: "x"}, spy)
	_, _, statErr := statWindowsLookup(ctx, 1, spy)

	s.Require().ErrorIs(inspectErr, context.Canceled)
	s.Require().ErrorIs(openErr, context.Canceled)
	s.Require().ErrorIs(statErr, context.Canceled)
	s.Empty(spy.calls)
}

const (
	walkShortName = "PROGRA~1"
	walkShortFile = `C:\PROGRA~1\Volta\volta.exe`
	walkLongFile  = `C:\Program Files\Volta\volta.exe`
	walkFinalLong = `\\?\C:\Program Files\Volta\volta.exe`
)

func (s *lookupModelSuite) TestWindowsWalkOpensAShortNameAndReadsTheLongPathFromTheLastHandle() {
	for _, path := range []string{
		walkShortFile, `c:/progra~1/Volta/volta.exe`, `C:\Program Files\VOLTA~1\volta.exe`,
		`C:\Program Files\Volta\VOLTA~1.EXE`,
	} {
		spy := s.walkSpy()
		spy.final = walkFinalLong

		observed, err := inspectWindowsLookup(context.Background(), path, spy)

		s.Require().NoError(err, path)
		s.Equal(walkLongFile, observed.resolved, path)
		s.Same(spy.lastInfo, observed.info, path)
		s.Equal("final", spy.calls[len(spy.calls)-1], path)
		s.Equal(uintptr(4), spy.opens, path)
		s.Empty(spy.live, path)
	}
}

func (s *lookupModelSuite) TestWindowsWalkNeverAsksForALongPathWithoutAShortName() {
	spy := s.walkSpy()
	spy.final = walkFinalLong

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().NoError(err)
	s.NotContains(spy.calls, "final")
}

func (s *lookupModelSuite) TestWindowsWalkDefersWhenTheLongPathDoesNotMatchTheGivenPath() {
	for name, final := range map[string]string{
		"no final path":      "",
		"short not expanded": `\\?\C:\PROGRA~1\Volta\volta.exe`,
		"no verbatim":        `C:\Program Files\Volta\volta.exe`,
		"other drive":        `\\?\D:\Program Files\Volta\volta.exe`,
		"unc":                `\\?\UNC\server\share\Volta\volta.exe`,
		"volume guid":        `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\Program Files\Volta\volta.exe`,
		"device namespace":   `\\.\C:\Program Files\Volta\volta.exe`,
		"one component up":   `\\?\C:\Volta\volta.exe`,
		"one component add":  `\\?\C:\a\Program Files\Volta\volta.exe`,
		"plain name moved":   `\\?\C:\Program Files\Other\volta.exe`,
		"root":               `\\?\C:\`,
		"trailing":           `\\?\C:\Program Files\Volta\volta.exe\`,
		"stream":             `\\?\C:\Program Files\Volta\volta.exe:x`,
	} {
		spy := s.walkSpy()
		spy.final = final

		observed, err := inspectWindowsLookup(context.Background(), walkShortFile, spy)

		s.Require().ErrorIs(err, errLookupDeferred, name)
		s.Nil(observed.info, name)
		s.Empty(observed.resolved, name)
		s.Empty(spy.live, name)
	}
}

func (s *lookupModelSuite) TestWindowsWalkDefersWhenTheLongPathCannotBeRead() {
	spy := s.walkSpy()
	spy.finalErr = errors.New("synthetic final path failure")

	_, err := inspectWindowsLookup(context.Background(), walkShortFile, spy)

	s.Require().ErrorIs(err, errLookupDeferred)
	s.Empty(spy.live)
}

func (s *lookupModelSuite) TestWindowsWalkStopsOnCancellationAroundTheLongPath() {
	ctx, cancel := context.WithCancel(context.Background())
	spy := s.walkSpy()
	spy.final = walkFinalLong
	spy.afterCall = func() {
		if len(spy.calls) > 0 && spy.calls[len(spy.calls)-1] == "final" {
			cancel()
		}
	}

	_, err := inspectWindowsLookup(ctx, walkShortFile, spy)

	s.Require().ErrorIs(err, context.Canceled)
	s.Empty(spy.live)
}

func (s *lookupModelSuite) TestWindowsWalkStillStopsAtAReparsePointUnderAShortName() {
	spy := s.walkSpy()
	spy.reparseAt = 2
	spy.final = walkFinalLong

	observed, err := inspectWindowsLookup(context.Background(), walkShortFile, spy)

	s.Require().ErrorIs(err, errLookupDeferred)
	s.True(observed.symlink)
	s.NotContains(spy.calls, "final")
	s.Equal(uintptr(2), spy.opens)
	s.Empty(spy.live)
}

func (s *lookupModelSuite) TestWindowsWalkKeepsLookingAtANameWithATildeThatIsNotAShortName() {
	for _, part := range []string{"a~b", "~", "tilde~", "~x1", "docker~.exe", walkShortName, "a~1b", "x~9", "~0"} {
		s.True(windowsLookupComponent(part), part)
	}
	for _, part := range []string{"a~b", "~", "tilde~", "~x1", "docker~.exe"} {
		s.False(shortNameComponent(part), part)
	}
	for _, part := range []string{"PROGRA~1", "a~1b", "x~9", "~0"} {
		s.True(shortNameComponent(part), part)
	}
}

func (s *lookupModelSuite) TestAShortNameCannotHideANonexecutableLongSuffix() {
	spy := s.walkSpy()
	spy.directories = 3
	spy.final = `\\?\C:\bin\docker.exec`
	environment := s.windowsEnvironment(nil)
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{`C:\bin\DOCKER~1.EXE`},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileNonexecutable, result.Candidates[0].State)
}

const (
	rootShort = `C:\Users\SOMEON~1\mise`
	rootLong  = `C:\Users\Someone Long\mise`
	rootShim  = rootLong + `\shims\docker.exe`
)

// launcherRootEnvironment answers the walk of the launcher root and of a
// candidate with separate spies, so a test can set what each one reads.
func (s *lookupModelSuite) launcherRootEnvironment(
	root string,
) (environment LookupEnvironment, rootSpy, fileSpy *lookupMetadataSpy) {
	rootSpy, fileSpy = s.walkSpy(), s.walkSpy()
	rootSpy.directories, fileSpy.directories = 20, 6
	rootSpy.final = `\\?\` + rootLong
	environment = s.windowsEnvironment(map[string]string{testMiseDir: root})
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		if path == root {
			return inspectWindowsLookup(ctx, path, rootSpy)
		}
		return inspectWindowsLookup(ctx, path, fileSpy)
	}
	return environment, rootSpy, fileSpy
}

func (s *lookupModelSuite) lookupShim(
	ctx context.Context,
	environment LookupEnvironment,
	path string,
) (LookupResult, error) {
	return environment.Lookup(ctx, LookupRequest{
		Command: testDocker, ReviewedLocations: []string{path},
	})
}

func (s *lookupModelSuite) TestAShortSpelledLauncherRootMatchesTheLongPathUnderIt() {
	environment, rootSpy, _ := s.launcherRootEnvironment(rootShort)

	result, err := s.lookupShim(context.Background(), environment, rootShim)

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.True(result.Candidates[0].Launcher)
	s.Equal("final", rootSpy.calls[len(rootSpy.calls)-1])
	s.Empty(rootSpy.live)
}

func (s *lookupModelSuite) TestALongSpelledLauncherRootIsNeverWalked() {
	environment, rootSpy, _ := s.launcherRootEnvironment(rootLong)

	result, err := s.lookupShim(context.Background(), environment, rootShim)

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.True(result.Candidates[0].Launcher)
	s.Empty(rootSpy.calls)
}

func (s *lookupModelSuite) TestARootThatDoesNotExpandDefersEveryCandidate() {
	for name, change := range map[string]func(*lookupMetadataSpy){
		"final path error": func(spy *lookupMetadataSpy) { spy.finalErr = errors.New("synthetic") },
		"other drive":      func(spy *lookupMetadataSpy) { spy.final = `\\?\D:\Users\Someone Long\mise` },
		"not expanded":     func(spy *lookupMetadataSpy) { spy.final = `\\?` + rootShort },
		"reparse point":    func(spy *lookupMetadataSpy) { spy.reparseAt = 3 },
		"no long path":     func(spy *lookupMetadataSpy) { spy.final = "" },
	} {
		environment, rootSpy, _ := s.launcherRootEnvironment(rootShort)
		change(rootSpy)

		result, err := s.lookupShim(context.Background(), environment, rootShim)

		s.Require().NoError(err, name)
		s.Require().Len(result.Candidates, 1, name)
		s.Equal(FileDeferred, result.Candidates[0].State, name)
		s.Equal(LookupInspectionDeferred, result.Candidates[0].ReasonCode, name)
		s.Empty(rootSpy.live, name)
	}
}

func (s *lookupModelSuite) TestARootThatIsNotThereLeavesTheCandidateAlone() {
	environment, rootSpy, _ := s.launcherRootEnvironment(rootShort)
	rootSpy.fileAt = 2

	result, err := s.lookupShim(context.Background(), environment, rootShim)

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.False(result.Candidates[0].Launcher)
}

func (s *lookupModelSuite) TestACanceledRootWalkStopsTheLookup() {
	ctx, cancel := context.WithCancel(context.Background())
	environment, rootSpy, fileSpy := s.launcherRootEnvironment(rootShort)
	rootSpy.afterCall = func() {
		if rootSpy.calls[len(rootSpy.calls)-1] == "final" {
			cancel()
		}
	}

	_, err := s.lookupShim(ctx, environment, rootShim)

	s.Require().ErrorIs(err, context.Canceled)
	s.Empty(fileSpy.calls)
	s.Empty(rootSpy.live)
}

func (s *lookupModelSuite) TestAShortLauncherRootIsNotWalkedOffWindows() {
	var inspected []string
	cwd := s.T().TempDir()
	environment, err := newLookupEnvironment(
		map[string]string{testMiseDir: filepath.Join(cwd, "SOMEON~1", "mise")}, cwd, false,
	)
	s.Require().NoError(err)
	environment.inspect = func(_ context.Context, path string) (lookupFile, error) {
		inspected = append(inspected, path)
		return lookupFile{}, fs.ErrNotExist
	}
	path := filepath.Join(cwd, "bin", testDocker)

	_, err = s.lookupShim(context.Background(), environment, path)

	s.Require().NoError(err)
	s.Equal([]string{path}, inspected)
}

func (s *lookupModelSuite) TestTheLongPathReadChecksTheContextFirst() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	spy := s.walkSpy()
	spy.final = walkFinalLong
	walk := windowsWalk{
		drive:     "C:",
		parts:     []string{walkShortName, "Volta", "volta.exe"},
		finalPath: true,
	}

	_, err := longWindowsPath(ctx, 1, walk, spy)

	s.Require().ErrorIs(err, context.Canceled)
	s.Empty(spy.calls)
}

func (s *lookupModelSuite) TestAShortPathIsClassifiedWithItsLongSpellingAndItsOwn() {
	for name, root := range map[string]string{"long root": rootLong, "short root": rootShort} {
		environment, _, fileSpy := s.launcherRootEnvironment(root)
		fileSpy.final = `\\?\` + rootShim
		lexical := `C:\Users\SOMEON~1\mise\shims\docker.exe`

		result, err := s.lookupShim(context.Background(), environment, lexical)

		s.Require().NoError(err, name)
		s.Require().Len(result.Candidates, 1, name)
		candidate := result.Candidates[0]
		s.Equal(lexical, candidate.LexicalPath, name)
		s.Equal(rootShim, candidate.ResolvedPath, name)
		s.True(candidate.Launcher, name)
	}
}

func (s *lookupModelSuite) TestWindowsWalkNormalizesTheResolvedSpelling() {
	spy := s.walkSpy()

	observed, err := inspectWindowsLookup(context.Background(), `C:/safe//bin\docker.exe`, spy)

	s.Require().NoError(err)
	s.Equal(walkSafeFile, observed.resolved)
}

func (s *lookupModelSuite) TestWindowsWalkTreatsAFileInTheMiddleAsMissing() {
	spy := s.walkSpy()
	spy.fileAt = 2

	_, err := inspectWindowsLookup(context.Background(), walkSafeFile, spy)

	s.Require().ErrorIs(err, fs.ErrNotExist)
	s.Equal(uintptr(2), spy.opens)
}

func (s *lookupModelSuite) TestWindowsWalkStopsAtEveryMetadataBoundaryOnCancellation() {
	for cancelAt := 1; cancelAt <= walkSteps; cancelAt++ {
		ctx, cancel := context.WithCancel(context.Background())
		spy := s.walkSpy()
		spy.afterCall = func() {
			if len(spy.calls) == cancelAt {
				cancel()
			}
		}

		observed, err := inspectWindowsLookup(ctx, walkSafeFile, spy)
		cancel()

		s.Require().ErrorIs(err, context.Canceled, cancelAt)
		s.Equal(lookupFile{}, observed, cancelAt)
		s.Len(spy.calls, cancelAt)
		s.Empty(spy.live, cancelAt)
	}
}

func (s *lookupModelSuite) TestWindowsWalkReportsCancellationBeforeDeferringADriveLookup() {
	cases := map[string]func(*lookupMetadataSpy){
		"non-local volume": func(spy *lookupMetadataSpy) { spy.target = strings.Repeat("x", 30) },
		"drive failure":    func(spy *lookupMetadataSpy) { spy.failure = walkDrive },
	}
	for name, configure := range cases {
		ctx, cancel := context.WithCancel(context.Background())
		spy := s.walkSpy()
		configure(spy)
		spy.afterCall = cancel

		observed, err := inspectWindowsLookup(ctx, walkSafeFile, spy)
		cancel()

		s.Require().ErrorIs(err, context.Canceled, name)
		s.NotErrorIs(err, errLookupDeferred, name)
		s.Equal(lookupFile{}, observed, name)
		s.Len(spy.calls, 1, name)
		s.Zero(spy.opens, name)
	}
}

func (s *lookupModelSuite) TestWindowsWalkComponentAndVolumePolicy() {
	for _, part := range []string{
		".", "..", "COM1.exe", "LPT9", "con", "trailing ", "trailing.", "bad\x00name", "a:b", "a*b",
	} {
		s.False(windowsLookupComponent(part), part)
	}
	for _, part := range []string{" spaced dir", "docker tool.exe", "snow-\u96ea.exe", "COM10.exe"} {
		s.True(windowsLookupComponent(part), part)
	}
	s.True(localWindowsVolume(`\Device\HarddiskVolume123`))
	s.False(localWindowsVolume(strings.Repeat("x", 30)))
	s.False(localWindowsVolume(`\Device\HarddiskVolume1a`))
}

func (s *lookupModelSuite) TestWindowsLookupNeverReachesMetadataForUnsafeEntries() {
	spy := &lookupMetadataSpy{t: s.T(), forbidCalls: true}
	environment := s.windowsEnvironment(map[string]string{envPath: strings.Join([]string{
		`\\server\share`, `\\.\pipe`, `\\?\UNC\server\share`, `C:bin`, `\bin`,
		`C:\safe\NUL`, `C:\safe\docker.exe:stream`,
	}, ";")})
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}

	result, err := environment.Lookup(context.Background(), LookupRequest{Command: testDocker})

	s.Require().NoError(err)
	s.Empty(result.Candidates)
	s.Equal(LookupMissing, result.ReasonCode)
	s.Empty(spy.calls)
}

func (s *lookupModelSuite) TestWindowsLookupDefersAVerbatimLocationBeforeMetadata() {
	spy := &lookupMetadataSpy{t: s.T(), forbidCalls: true}
	environment := s.windowsEnvironment(nil)
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{`\\?\C:\tools\docker.exe`},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.Nil(result.Candidates[0].Identity)
	s.Equal(LookupInspectionDeferred, result.ReasonCode)
	s.Empty(spy.calls)
}

func (s *lookupModelSuite) TestWindowsLookupRefusesRemoteAndDeviceRequestsBeforeMetadata() {
	spy := &lookupMetadataSpy{t: s.T(), forbidCalls: true}
	environment := s.windowsEnvironment(nil)
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}
	for _, command := range []string{
		walkShareExe, `\\.\pipe\docker.exe`, driveRelativeExe, "CON.exe", `\a.exe`,
	} {
		result, err := environment.Lookup(context.Background(), LookupRequest{
			Command: command, Explicit: true,
		})

		s.Require().NoError(err, command)
		s.Empty(result.Candidates, command)
		s.Equal(LookupInvalidPath, result.ReasonCode, command)
	}
	_, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{walkShareExe},
	})
	s.Require().Error(err)
	s.Empty(spy.calls)
}

func (s *lookupModelSuite) TestWindowsLookupRecordsTheHandleInfoAsTheIdentity() {
	spy := s.walkSpy()
	environment := s.windowsEnvironment(nil)
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{walkSafeFile},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileExecutable, result.Candidates[0].State)
	s.Empty(result.ReasonCode)
	s.Equal(walkSafeFile, result.Candidates[0].ResolvedPath)
	s.Require().NotNil(result.Candidates[0].Identity)
	s.Same(spy.lastInfo, result.Candidates[0].Identity.info)
}

func (s *lookupModelSuite) TestWindowsLookupReportsAReparsePointAsADeferredLink() {
	spy := s.walkSpy()
	spy.reparseAt = 2
	environment := s.windowsEnvironment(nil)
	environment.inspect = func(ctx context.Context, path string) (lookupFile, error) {
		return inspectWindowsLookup(ctx, path, spy)
	}

	result, err := environment.Lookup(context.Background(), LookupRequest{
		Command: testDocker, ReviewedLocations: []string{`C:\safe\link\docker.exe`},
	})

	s.Require().NoError(err)
	s.Require().Len(result.Candidates, 1)
	s.Equal(FileDeferred, result.Candidates[0].State)
	s.True(result.Candidates[0].IsSymlink)
	s.Empty(result.Candidates[0].ResolvedPath)
	s.Nil(result.Candidates[0].Identity)
}

type lookupMetadataSpy struct {
	t           testingT
	forbidCalls bool
	target      string
	calls       []string
	opens       uintptr
	reparseAt   uintptr
	fileAt      uintptr
	live        map[uintptr]bool
	failure     string
	failAt      int
	openFailure error
	parents     []uintptr
	onClose     func()
	afterCall   func()
	lastInfo    fs.FileInfo
	final       string
	finalErr    error
	directories uintptr
}

func (m *lookupMetadataSpy) finalPath(handle uintptr) (string, error) {
	m.record("final")
	m.expect(m.live[handle], "final path of a closed handle")
	m.expect(handle == m.opens, "final path of a handle other than the last one")
	return m.final, m.finalErr
}

func (m *lookupMetadataSpy) record(call string) {
	m.t.Helper()
	if m.forbidCalls {
		m.t.Fatalf("forbidden metadata call: %s", call)
	}
	m.calls = append(m.calls, call)
	if m.afterCall != nil {
		m.afterCall()
	}
}

func (m *lookupMetadataSpy) driveTarget(drive string) (string, error) {
	m.record("drive " + drive)
	if m.failure == walkDrive {
		return m.target, errors.New("synthetic drive failure")
	}
	return m.target, nil
}

func (m *lookupMetadataSpy) open(request windowsLookupOpen) (uintptr, error) {
	m.record("open " + request.name)
	m.parents = append(m.parents, request.parent)
	if request.parent != 0 {
		m.expect(m.live[request.parent], "open below a closed handle")
		m.expect(m.reparseAt != request.parent, "open below a reparse point")
		m.expect(!strings.Contains(request.name, `\`), "open of more than one component")
	}
	if m.failure == walkOpen && m.failAt <= 1 {
		if m.openFailure != nil {
			return 0, m.openFailure
		}
		return 0, errors.New("synthetic open failure")
	}
	if m.failure == walkOpen {
		m.failAt--
	}
	if m.live == nil {
		m.live = make(map[uintptr]bool)
	}
	m.opens++
	m.live[m.opens] = true
	return m.opens, nil
}

func (m *lookupMetadataSpy) stat(handle uintptr) (fs.FileInfo, bool, error) {
	m.record(walkStat)
	m.expect(m.live[handle], "stat of a closed handle")
	if m.failure == walkStat && m.failAt <= 1 {
		return nil, false, errors.New("synthetic stat failure")
	}
	if m.failure == walkStat {
		m.failAt--
	}
	directories := m.directories
	if directories == 0 {
		directories = 4
	}
	m.lastInfo = &walkInfo{directory: handle < directories && handle != m.fileAt}
	return m.lastInfo, handle == m.reparseAt, nil
}

func (m *lookupMetadataSpy) close(handle uintptr) {
	m.expect(m.live[handle], "close of a handle that is not open")
	delete(m.live, handle)
	if m.onClose != nil {
		m.onClose()
	}
}

func (m *lookupMetadataSpy) expect(ok bool, message string) {
	m.t.Helper()
	if !ok {
		m.t.Errorf("%s", message)
	}
}

type testingT interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

type walkInfo struct{ directory bool }

func (i *walkInfo) Name() string { return "entry" }
func (i *walkInfo) Size() int64  { return 0 }
func (i *walkInfo) Mode() fs.FileMode {
	if i.directory {
		return fs.ModeDir | 0o700
	}
	return 0o700
}
func (i *walkInfo) ModTime() time.Time { return time.Time{} }
func (i *walkInfo) IsDir() bool        { return i.directory }
func (i *walkInfo) Sys() any           { return nil }
