package ssh

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/stretchr/testify/suite"
)

const (
	aliasCanonicalHost = "myws.devsy"
	aliasPreferredHost = "friendly.devsy"
	aliasTestExec      = "/path/to/exec"
	aliasTestContext   = "ctx"
	aliasTestUser      = "dev"
)

type SSHAliasTestSuite struct {
	suite.Suite
	home    string
	sshDir  string
	cfgPath string
}

func TestSSHAliasSuite(t *testing.T) {
	suite.Run(t, new(SSHAliasTestSuite))
}

func (s *SSHAliasTestSuite) SetupTest() {
	s.home = s.T().TempDir()
	s.T().Setenv("HOME", s.home)
	s.T().Setenv("USERPROFILE", s.home)
	s.sshDir = filepath.Join(s.home, ".ssh")
	s.Require().NoError(os.MkdirAll(s.sshDir, 0o700))
	s.cfgPath = filepath.Join(s.sshDir, "config")
}

func (s *SSHAliasTestSuite) TestDualHostLineProxyCommand() {
	result, err := addHostSection("", aliasTestExec, addHostParams{
		host:          aliasCanonicalHost,
		preferredHost: aliasPreferredHost,
		user:          aliasTestUser,
		context:       aliasTestContext,
		workspace:     "myws",
	})
	s.Require().NoError(err)

	lines := strings.Split(result, "\n")
	s.Equal(MarkerStartPrefix+aliasCanonicalHost, lines[0])
	s.Equal("Host "+aliasPreferredHost+" "+aliasCanonicalHost, lines[1])
	s.Contains(result, "--user dev myws")
	s.Equal(MarkerEndPrefix+aliasCanonicalHost, lines[len(lines)-1])
}

func (s *SSHAliasTestSuite) TestDualHostLineTunnel() {
	result, err := addHostSection("", aliasTestExec, addHostParams{
		host:          aliasCanonicalHost,
		preferredHost: aliasPreferredHost,
		user:          aliasTestUser,
		tunnelPort:    2222,
	})
	s.Require().NoError(err)

	s.Contains(result, "Host "+aliasPreferredHost+" "+aliasCanonicalHost+"\n")
	s.Contains(result, "Port 2222")
}

func (s *SSHAliasTestSuite) TestHostLineDedupesEmptyAndEqual() {
	s.Equal("Host "+aliasCanonicalHost, hostLine(aliasCanonicalHost, ""))
	s.Equal("Host "+aliasCanonicalHost, hostLine(aliasCanonicalHost, aliasCanonicalHost))
	s.Equal("Host "+aliasCanonicalHost, hostLine(aliasCanonicalHost, "MYWS.devsy"))
}

func (s *SSHAliasTestSuite) TestConfigureWritesPreferredHost() {
	s.Require().NoError(ConfigureSSHConfig(SSHConfigParams{
		SSHConfigPath: s.cfgPath,
		Context:       aliasTestContext,
		Workspace:     "myws",
		User:          aliasTestUser,
		PreferredHost: aliasPreferredHost,
	}))

	s.Contains(s.read(s.cfgPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost+"\n")
}

func (s *SSHAliasTestSuite) TestExactMarkerMatch() {
	other := s.managedBlock("foo.devsy-other")
	own := s.managedBlock("foo.devsy")
	s.write(s.cfgPath, other+"\n\n"+own+"\n")

	s.Require().NoError(RemoveFromConfig("foo", s.cfgPath, ""))

	result := s.read(s.cfgPath)
	s.Contains(result, other)
	s.NotContains(result, MarkerStartPrefix+"foo.devsy\n")
}

func (s *SSHAliasTestSuite) TestExactMarkerMatchGetUser() {
	s.write(
		s.cfgPath,
		MarkerStartPrefix+"foo.devsy-other\nHost foo.devsy-other\n  User other\n"+
			MarkerEndPrefix+"foo.devsy-other\n",
	)

	user, err := GetUser("foo", s.cfgPath, "")
	s.Require().NoError(err)
	s.Equal("root", user)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesRestoresOnCommitError() {
	original := "Host *\n  IdentityFile ~/.ssh/id\n\n" +
		MarkerStartPrefix + aliasCanonicalHost + "\n" +
		"Host " + aliasCanonicalHost + "\n  User custom\n  ProxyCommand \"x\" y\n" +
		MarkerEndPrefix + aliasCanonicalHost + "\n\nMatch exec \"true\"\n  User cond\n"
	s.write(s.cfgPath, original)
	expected := strings.Replace(
		original,
		"Host "+aliasCanonicalHost+"\n",
		"Host "+aliasPreferredHost+" "+aliasCanonicalHost+"\n",
		1,
	)

	commitErr := errors.New("commit failed")
	var duringCommit string
	updated, err := s.replace("", aliasPreferredHost, func() error {
		duringCommit = s.read(s.cfgPath)

		return commitErr
	})
	s.Require().ErrorIs(err, commitErr)
	s.False(updated)
	s.Equal(expected, duringCommit)
	s.Equal(original, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesCommitSuccessKeepsRewrite() {
	original := s.managedBlock(aliasCanonicalHost) + "\n"
	s.write(s.cfgPath, original)

	called := 0
	updated, err := s.replace("", aliasPreferredHost, countingCommit(&called))
	s.Require().NoError(err)
	s.True(updated)
	s.Equal(1, called)
	s.Contains(s.read(s.cfgPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesRollbackPreservesLockAgainstConcurrentWriters() {
	original := s.managedBlock(aliasCanonicalHost) + "\n"
	s.write(s.cfgPath, original)

	inCommit := make(chan struct{})
	release := make(chan struct{})
	commitErr := errors.New("commit failed")
	result := make(chan error, 1)
	go func() {
		_, err := s.replace("", aliasPreferredHost, func() error {
			close(inCommit)
			<-release

			return commitErr
		})
		result <- err
	}()
	<-inCommit

	writerDone := make(chan error, 1)
	go func() {
		writerDone <- ConfigureSSHConfig(SSHConfigParams{
			SSHConfigPath: s.cfgPath,
			Context:       "default",
			Workspace:     "other",
			User:          "root",
		})
	}()

	select {
	case err := <-writerDone:
		close(release)
		s.Require().ErrorIs(<-result, commitErr)
		s.T().Fatalf("concurrent ssh config writer returned while commit held the lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(release)
	s.Require().ErrorIs(<-result, commitErr)
	s.Require().NoError(<-writerDone)

	final := s.read(s.cfgPath)
	s.Contains(final, strings.TrimSuffix(original, "\n"))
	s.Contains(final, MarkerStartPrefix+"other.devsy")
	s.NotContains(final, "Host "+aliasPreferredHost)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesClearsPreferred() {
	s.write(
		s.cfgPath,
		MarkerStartPrefix+aliasCanonicalHost+"\nHost "+aliasPreferredHost+" "+aliasCanonicalHost+
			"\n  User u\n"+MarkerEndPrefix+aliasCanonicalHost+"\n",
	)

	updated, err := s.replace("", "", nil)
	s.Require().NoError(err)
	s.True(updated)
	s.Contains(s.read(s.cfgPath), "\nHost "+aliasCanonicalHost+"\n")
	s.NotContains(s.read(s.cfgPath), aliasPreferredHost)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesNoopReportsNotUpdated() {
	content := s.managedBlock(aliasCanonicalHost) + "\n"
	s.write(s.cfgPath, content)

	called := 0
	updated, err := s.replace("", "", countingCommit(&called))
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(1, called)
	s.Equal(content, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesIncludePathWins() {
	includePath := filepath.Join(s.sshDir, "devsy_config")
	s.write(s.cfgPath, "Host *\n  User x\n")
	s.write(includePath, s.managedBlock(aliasCanonicalHost)+"\n")

	updated, err := s.replace(includePath, aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.True(updated)
	s.Contains(s.read(includePath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
	s.Equal("Host *\n  User x\n", s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesNoSectionRunsCommit() {
	content := s.managedBlock("other.devsy") + "\n"
	s.write(s.cfgPath, content)

	called := 0
	updated, err := s.replace("", aliasPreferredHost, countingCommit(&called))
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(1, called)
	s.Equal(content, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesMissingFileRunsCommit() {
	called := 0
	updated, err := s.replace("", aliasPreferredHost, countingCommit(&called))
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(1, called)
	s.NoFileExists(s.cfgPath)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesIgnoresSimilarMarker() {
	content := s.managedBlock("myws.devsy-other") + "\n"
	s.write(s.cfgPath, content)

	updated, err := s.replace("", aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(content, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesMissingFileVerifyAndCommitHoldLock() {
	lockPath := s.cfgPath + configLockSuffix
	heldDuring := map[string]bool{}
	probe := func(name string) func() error {
		return func() error {
			probeLock := flock.New(lockPath)
			locked, err := probeLock.TryLock()
			if locked {
				_ = probeLock.Unlock()
			}
			heldDuring[name] = err == nil && !locked

			return nil
		}
	}

	updated, err := ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
		Verify:        probe("verify"),
	}, probe("commit"))
	s.Require().NoError(err)
	s.False(updated)
	s.True(heldDuring["verify"])
	s.True(heldDuring["commit"])
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesSkipsBlockWithoutEndMarker() {
	content := MarkerStartPrefix + aliasCanonicalHost + "\nHost " + aliasCanonicalHost +
		"\n  User " + aliasTestUser + "\n"
	s.write(s.cfgPath, content)

	updated, err := s.replace("", aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(content, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesSkipsBlockWithoutEndMarkerOrHostLine() {
	content := "Host other\n  User x\n" + MarkerStartPrefix + aliasCanonicalHost +
		"\n  User " + aliasTestUser + "\n"
	s.write(s.cfgPath, content)

	rewritten, found := s.rewriteUnchecked(content)
	s.False(found)
	s.Equal(content, rewritten)

	updated, err := s.replace("", aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.False(updated)
	s.Equal(content, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestRewriteHostLinesRewritesOnlyClosedBlockAfterUnclosedOne() {
	unclosed := MarkerStartPrefix + aliasCanonicalHost + "\nHost " + aliasCanonicalHost + "\n"
	closed := s.managedBlock(aliasCanonicalHost) + "\n"

	rewritten, found := s.rewriteUnchecked(unclosed + closed)
	s.True(found)
	s.True(strings.HasPrefix(rewritten, unclosed))
	s.Contains(rewritten[len(unclosed):], "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
}

func (s *SSHAliasTestSuite) TestRewriteHostLinesSkipsUnterminatedBlockBeforeRestart() {
	start := MarkerStartPrefix + aliasCanonicalHost + "\nHost " + aliasCanonicalHost + "\n"
	content := start + start

	rewritten, found := s.rewriteUnchecked(content)
	s.False(found)
	s.Equal(content, rewritten)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesAcceptsMarkersWithTrailingComment() {
	content := MarkerStartPrefix + aliasCanonicalHost + " # managed\nHost " + aliasCanonicalHost +
		"\n  User " + aliasTestUser + "\n" + MarkerEndPrefix + aliasCanonicalHost + " # note\n"
	s.write(s.cfgPath, content)

	updated, err := s.replace("", aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.True(updated)
	s.Contains(s.read(s.cfgPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
}

func (s *SSHAliasTestSuite) TestIsMarkerLineBoundaries() {
	marker := MarkerEndPrefix + aliasCanonicalHost
	s.True(isMarkerLine(marker, marker))
	s.True(isMarkerLine(marker+" \t\r", marker))
	s.True(isMarkerLine(marker+" # note", marker))
	s.True(isMarkerLine(marker+"\t# note", marker))
	s.False(isMarkerLine(marker+"-other", marker))
	s.False(isMarkerLine(marker+"#note", marker))
	s.False(isMarkerLine(marker[:len(marker)-1], marker))
}

func (s *SSHAliasTestSuite) TestRemoveFromConfigHonorsCommentedEndMarker() {
	other := s.managedBlock(aliasCanonicalHost + "-other")
	own := MarkerStartPrefix + aliasCanonicalHost + "\nHost " + aliasCanonicalHost +
		"\n" + MarkerEndPrefix + aliasCanonicalHost + " # note"
	s.write(s.cfgPath, other+"\n"+own+"\nHost keep\n")

	result, err := removeFromConfig(s.cfgPath, aliasCanonicalHost)
	s.Require().NoError(err)
	s.Equal(other+"\nHost keep", result)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesFollowsSymlinkAndKeepsMode() {
	if runtime.GOOS == windowsGOOS {
		s.T().Skip("symlink and mode semantics differ on windows")
	}

	realPath := filepath.Join(s.home, "real_config")
	s.write(realPath, s.managedBlock(aliasCanonicalHost)+"\n")
	s.Require().NoError(os.Chmod(realPath, 0o400))
	s.Require().NoError(os.Symlink(realPath, s.cfgPath))

	updated, err := s.replace("", aliasPreferredHost, nil)
	s.Require().NoError(err)
	s.True(updated)

	info, err := os.Lstat(s.cfgPath)
	s.Require().NoError(err)
	s.NotZero(info.Mode() & os.ModeSymlink)
	s.Contains(s.read(realPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)

	realInfo, err := os.Stat(realPath)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o400), realInfo.Mode().Perm())
}

func (s *SSHAliasTestSuite) TestFindHostConflictsExcludesOwnBlock() {
	s.write(
		s.cfgPath,
		s.managedBlock(aliasCanonicalHost)+"\n"+
			"Host "+aliasPreferredHost+"\n  User x\n",
	)

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost, aliasCanonicalHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Equal([]HostConflict{{Host: aliasPreferredHost, File: s.cfgPath}}, conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsOwnPreferredInsideOwnBlock() {
	s.write(
		s.cfgPath,
		MarkerStartPrefix+aliasCanonicalHost+"\nHost "+aliasPreferredHost+" "+aliasCanonicalHost+
			"\n  User u\n"+MarkerEndPrefix+aliasCanonicalHost+"\n",
	)

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Empty(conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsIgnoresWildcards() {
	s.write(s.cfgPath, "Host *\n  User x\nHost *.devsy friendly.*\n  User y\nHost ?riendly.devsy\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Empty(conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsCaseInsensitiveMultiToken() {
	s.write(s.cfgPath, "host Other FRIENDLY.DEVSY\n  User x\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Equal([]HostConflict{{Host: aliasPreferredHost, File: s.cfgPath}}, conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsTraversesIncludes() {
	confD := filepath.Join(s.sshDir, "conf.d")
	absInclude := filepath.Join(s.home, "elsewhere", "extra")
	s.write(s.cfgPath, "Include conf.d/*\nInclude ~/elsewhere/extra\nInclude missing/*\n")
	s.write(filepath.Join(confD, "a"), "Host unrelated\n")
	s.write(filepath.Join(confD, "b"), "Host "+aliasPreferredHost+"\n")
	s.write(absInclude, "Host second.devsy\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost, "second.devsy"}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.ElementsMatch([]HostConflict{
		{Host: aliasPreferredHost, File: filepath.Join(confD, "b")},
		{Host: "second.devsy", File: absInclude},
	}, conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsQuotedIncludeWithSpaces() {
	spaced := filepath.Join(s.sshDir, "conf.d", "team hosts")
	s.write(s.cfgPath, "Include \"conf.d/team hosts\"\n")
	s.write(spaced, "Host other \"friendly.devsy\"\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Equal([]HostConflict{{Host: aliasPreferredHost, File: spaced}}, conflicts)
}

func (s *SSHAliasTestSuite) TestConfigArgumentsQuoting() {
	s.Equal(
		[]string{"a b", "c", "d e", ""},
		configArguments("Include \"a b\" c \"d e\" \"\""),
	)
	s.Equal([]string{"a b", "c"}, configArguments("Include = \"a b\"\tc"))
	s.Empty(configArguments("Host"))
}

func (s *SSHAliasTestSuite) TestHostLineRejectsUnsafePreferredHost() {
	canonical := "Host " + aliasCanonicalHost
	s.Equal(canonical, hostLine(aliasCanonicalHost, "evil\n  ProxyCommand x.devsy"))
	s.Equal(canonical, hostLine(aliasCanonicalHost, "a b.devsy"))
	s.Equal(canonical, hostLine(aliasCanonicalHost, "a\tb.devsy"))
	s.Equal(canonical, hostLine(aliasCanonicalHost, "friendly.devsy\n"))
	s.Equal(canonical, hostLine(aliasCanonicalHost, "-friendly.devsy"))
	s.Equal(canonical, hostLine(aliasCanonicalHost, "friendly"))
	s.Equal(
		"Host Friendly.DEVSY "+aliasCanonicalHost,
		hostLine(aliasCanonicalHost, "Friendly.DEVSY"),
	)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesVerifyFailureSkipsWriteAndCommit() {
	original := s.managedBlock(aliasCanonicalHost) + "\n"
	s.write(s.cfgPath, original)
	verifyErr := errors.New("conflict appeared")
	called := 0

	updated, err := ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
		Verify:        func() error { return verifyErr },
	}, countingCommit(&called))
	s.Require().ErrorIs(err, verifyErr)
	s.False(updated)
	s.Zero(called)
	s.Equal(original, s.read(s.cfgPath))
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesVerifyDetectsConflictAddedBeforeLock() {
	s.write(s.cfgPath, s.managedBlock(aliasCanonicalHost)+"\n")
	checks := 0
	verify := func() error {
		checks++
		conflicts, err := FindHostConflicts(
			s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
		)
		if err != nil {
			return err
		}
		if len(conflicts) > 0 {
			return errors.New("conflict " + conflicts[0].Host)
		}

		return nil
	}
	s.Require().NoError(verify())
	s.write(
		s.cfgPath,
		s.read(s.cfgPath)+"Host "+aliasPreferredHost+"\n  User racer\n",
	)
	called := 0

	updated, err := ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
		Verify:        verify,
	}, countingCommit(&called))
	s.Require().Error(err)
	s.False(updated)
	s.Zero(called)
	s.Equal(2, checks)
	s.NotContains(s.read(s.cfgPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesVerifyRunsWhenConfigMissing() {
	verifyErr := errors.New("conflict appeared")
	called := 0

	_, err := ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
		Verify:        func() error { return verifyErr },
	}, countingCommit(&called))
	s.Require().ErrorIs(err, verifyErr)
	s.Zero(called)
}

func (s *SSHAliasTestSuite) TestReplaceHostAliasesVerifyPassRewrites() {
	s.write(s.cfgPath, s.managedBlock(aliasCanonicalHost)+"\n")

	updated, err := ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
		Verify:        func() error { return nil },
	}, nil)
	s.Require().NoError(err)
	s.True(updated)
	s.Contains(s.read(s.cfgPath), "Host "+aliasPreferredHost+" "+aliasCanonicalHost)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsScansIncludeTargetPath() {
	includePath := filepath.Join(s.sshDir, "devsy_config")
	s.write(s.cfgPath, "Host a\n")
	s.write(includePath, "Host "+aliasPreferredHost+"\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, includePath, []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Equal([]HostConflict{{Host: aliasPreferredHost, File: includePath}}, conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsMissingFiles() {
	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Empty(conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsIncludeCycleTerminates() {
	other := filepath.Join(s.sshDir, "loop")
	s.write(s.cfgPath, "Include loop\n")
	s.write(other, "Include config\nHost "+aliasPreferredHost+"\n")

	conflicts, err := FindHostConflicts(
		s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost,
	)
	s.Require().NoError(err)
	s.Equal([]HostConflict{{Host: aliasPreferredHost, File: other}}, conflicts)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsDepthLimit() {
	for i := 0; i <= maxIncludeDepth+1; i++ {
		name := filepath.Join(s.sshDir, "chain"+string(rune('a'+i)))
		next := "chain" + string(rune('a'+i+1))
		s.write(name, "Include "+next+"\n")
	}
	s.write(s.cfgPath, "Include chaina\n")

	_, err := FindHostConflicts(s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost)
	s.Error(err)
}

func (s *SSHAliasTestSuite) TestFindHostConflictsUnreadableIncludeFails() {
	if runtime.GOOS == windowsGOOS || os.Geteuid() == 0 {
		s.T().Skip("file permissions are not enforced here")
	}

	locked := filepath.Join(s.sshDir, "locked")
	s.write(locked, "Host x\n")
	s.Require().NoError(os.Chmod(locked, 0o000))
	s.T().Cleanup(func() { _ = os.Chmod(locked, 0o600) })
	s.write(s.cfgPath, "Include locked\n")

	_, err := FindHostConflicts(s.cfgPath, "", []string{aliasPreferredHost}, aliasCanonicalHost)
	s.Error(err)
}

func (s *SSHAliasTestSuite) replace(
	includePath, preferredHost string,
	commit func() error,
) (bool, error) {
	return ReplaceHostAliasesWithCommit(AliasReplacement{
		ConfigPath:    s.cfgPath,
		IncludePath:   includePath,
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: preferredHost,
	}, commit)
}

func (s *SSHAliasTestSuite) rewriteUnchecked(content string) (string, bool) {
	rewritten, found, err := rewriteHostLines(content, s.cfgPath, AliasReplacement{
		CanonicalHost: aliasCanonicalHost,
		PreferredHost: aliasPreferredHost,
	}, nil)
	s.Require().NoError(err)

	return rewritten, found
}

func countingCommit(called *int) func() error {
	return func() error {
		*called++

		return nil
	}
}

func (s *SSHAliasTestSuite) write(path, content string) {
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	s.Require().NoError(os.WriteFile(path, []byte(content), 0o600))
}

func (s *SSHAliasTestSuite) read(path string) string {
	data, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)

	return string(data)
}

func (s *SSHAliasTestSuite) managedBlock(host string) string {
	return MarkerStartPrefix + host + "\nHost " + host + "\n  User " + aliasTestUser + "\n" +
		MarkerEndPrefix + host
}
