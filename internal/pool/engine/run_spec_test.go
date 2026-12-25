//go:build !windows

package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
)

const runConfigName = "devcontainer.json"

const resolvedRunImage = "sha256:0000000000000000000000000000000000000000000000000000000000000002"

func (s *EngineSuite) TestRefusedPreparationDoesNotAdmitOrAudit() {
	for _, tc := range []struct{ name, parent string }{
		{"parent localEnv", `{"postCreateCommand":"echo ${localEnv:REFUSAL_CANARY}"}`},
		{"parent env", `{"postCreateCommand":"echo ${env:REFUSAL_CANARY}"}`},
		{"parent feature option", `{"features":{"./tool":{"option":"${localEnv:REFUSAL_CANARY}"}}}`},
	} {
		s.Run(tc.name, func() { s.assertNoAdmissionForParent(tc.parent) })
	}
}

func (s *EngineSuite) assertNoAdmissionForParent(parent string) {
	f := s.setupRun()
	dir := s.T().TempDir()
	req := specbuild.Request{WorkspaceRoot: dir, SourceDir: dir, Home: s.T().TempDir()}
	req.DevcontainerPath = runConfigName
	data := []byte(`{"extends":"parent.json","image":"base:test","postCreateCommand":"echo safe"}`)
	s.Require().NoError(os.WriteFile(filepath.Join(dir, req.DevcontainerPath), data, 0o600))
	s.Require().NoError(os.WriteFile(filepath.Join(dir, "parent.json"), []byte(parent), 0o600))
	err := prepareThenRun(s.T(), f.eng, req)
	var refusal *spawnpolicy.Refusal
	s.Require().ErrorAs(err, &refusal)
	s.Equal(spawnpolicy.ReasonHostEnvRef, refusal.Reason)
	sessions, err := s.store.List()
	s.Require().NoError(err)
	s.Empty(sessions)
	s.Empty(s.events())
	s.Empty(f.channels.log)
}

func prepareThenRun(t *testing.T, e *Engine, req specbuild.Request) error {
	t.Helper()
	built, err := specbuild.Prepare(t.Context(), req, testImageResolver(resolvedRunImage))
	if err != nil {
		return err
	}
	_, err = e.RunWithSpec(t.Context(), runKey, noopJob, built)
	return err
}

func (s *EngineSuite) TestRunWithSpecOverridesFallback() {
	f := s.setupRun()
	dir := s.T().TempDir()
	req := specbuild.Request{
		WorkspaceRoot:    dir,
		SourceDir:        dir,
		Home:             s.T().TempDir(),
		DevcontainerPath: runConfigName,
		Egress:           &provider.EgressSpec{Image: sidecarImage},
	}
	data := []byte(
		`{"image":"base:test","workspaceFolder":"/workspaces/${localWorkspaceFolderBasename}/project"}`,
	)
	s.Require().NoError(os.WriteFile(filepath.Join(dir, req.DevcontainerPath), data, 0o600))
	built, err := specbuild.Prepare(s.T().Context(), req, testImageResolver(resolvedRunImage))
	s.Require().NoError(err)
	adm, err := f.eng.RunWithSpec(s.T().Context(), runKey, noopJob, built)
	s.Require().NoError(err)
	s.NotEmpty(adm.Session.ID)
	s.Equal(adm.Session.ID, f.provider.spec.Session)
	s.Equal(resolvedRunImage, f.provider.spec.Image)
	s.Equal("/workspaces/"+filepath.Base(dir)+"/project", f.provider.spec.WorkspaceFolder)
	s.Require().NotNil(f.provider.spec.Egress)
	s.Equal(sidecarImage, f.provider.spec.Egress.Image)
	s.Equal(runSocket, f.provider.spec.Egress.EventsSocket)
	s.Equal(session.StateDeleted, adm.Session.State)
}

type folderProbe struct {
	name, declared, explicit, basename string
	reason                             spawnpolicy.Reason
}

func (s *EngineSuite) TestInvalidWorkspaceFolderDoesNotAdmit() {
	const containerRoot = "/workspaces/"
	const bareDollar = "a$b"
	for _, probe := range []folderProbe{
		{name: "traversal", declared: "../../etc"},
		{name: "root", declared: "/"},
		{name: "proc", declared: "/proc"},
		{name: "unclean", declared: "/workspaces/../etc"},
		{name: "relative", declared: "relative"},
		{name: "prefix only", declared: containerRoot},
		{name: "workspace root", declared: "/workspaces"},
		{name: "different prefix", declared: "/workspaces-other/path"},
		{name: "dot element", declared: containerRoot + "a/./b"},
		{name: "empty element", declared: "/workspaces/a//b"},
		{name: "mount separator", declared: "/workspaces/a,source=/etc"},
		{name: "newline", declared: containerRoot + "a\nb"},
		{name: "NUL", declared: containerRoot + "a\x00b"},
		{name: "quote", declared: containerRoot + "a\"b"},
		{name: "backslash", declared: containerRoot + "a\\b"},
		{name: "colon", declared: containerRoot + "a:b"},
		{name: "equals", declared: containerRoot + "a=b"},
		{name: "declared bare dollar", declared: containerRoot + bareDollar},
		{name: "backtick", declared: containerRoot + "a`b"},
		{name: "space", declared: containerRoot + "a b"},
		{name: "unicode space", declared: containerRoot + "a\u00a0b"},
		{name: "element length", declared: containerRoot + strings.Repeat("x", 129)},
		{name: "total length", declared: containerRoot + strings.Repeat("a", 125) + "/" + strings.Repeat("b", 125)},
		{name: "host workspace", declared: "${localWorkspaceFolder}"},
		{name: "recursive workspace", declared: "${containerWorkspaceFolder}/x"},
		{name: "container ID", declared: "${devcontainerId}"},
		{name: "unresolved in valid prefix", declared: containerRoot + "${devcontainerId}"},
		{name: "explicit bare dollar", explicit: containerRoot + bareDollar},
		{name: "explicit traversal", explicit: "../req", declared: containerRoot + "valid"},
		{name: "explicit host token", explicit: "${localWorkspaceFolder}"},
		{name: "explicit unresolved", explicit: containerRoot + "${localWorkspaceFolder}"},
		{name: "default comma", basename: "a,b"},
		{name: "default newline", basename: "a\nb"},
		{name: "default quote", basename: "a\"b"},
		{name: "default backslash", basename: "a\\b"},
		{name: "default colon", basename: "a:b"},
		{name: "default equals", basename: "a=b"},
		{name: "default bare dollar", basename: bareDollar},
		{name: "default backtick", basename: "a`b"},
		{name: "default length", basename: strings.Repeat("x", 200)},
		{name: "process and request env", declared: "${localEnv:X}", reason: spawnpolicy.ReasonHostEnvRef},
	} {
		s.Run(probe.name, func() { s.assertNoAdmissionForFolder(probe) })
	}
}

func (s *EngineSuite) TestWorkspaceFolderAllowlistDoesNotAdmit() {
	for _, tc := range []struct{ name, element string }{
		{"Hangul filler", "a\u3164b"},
		{"Braille blank", "a\u2800b"},
		{"Cyrillic a", "a\u0430b"},
		{"NFD e acute", "ae\u0301b"},
		{"semicolon", "a;b"},
		{"apostrophe", "a'b"},
		{"ampersand", "a&b"},
		{"pipe", "a|b"},
		{"left parenthesis", "a(b"},
		{"right parenthesis", "a)b"},
		{"asterisk", "a*b"},
		{"question mark", "a?b"},
		{"left bracket", "a[b"},
		{"right bracket", "a]b"},
		{"percent", "a%b"},
		{"hash", "a#b"},
		{"exclamation mark", "a!b"},
	} {
		s.Run(tc.name, func() {
			s.assertNoAdmissionForFolder(
				folderProbe{declared: "/workspaces/" + tc.element + "/child"},
			)
		})
	}
	s.Run("default punctuation", func() {
		s.assertNoAdmissionForFolder(folderProbe{basename: "a;b"})
	})
}

func (s *EngineSuite) assertNoAdmissionForFolder(probe folderProbe) {
	f := s.setupRun()
	dir := s.T().TempDir()
	req := specbuild.Request{
		WorkspaceRoot: dir, SourceDir: dir, Home: s.T().TempDir(),
		DevcontainerPath: runConfigName, ContainerWorkspaceFolder: probe.explicit,
		Egress: &provider.EgressSpec{Image: sidecarImage},
		Env:    map[string]string{"X": "/workspaces/from-request"},
	}
	s.T().Setenv("X", "/workspaces/from-process")
	if probe.basename != "" {
		req.SourceDir = filepath.Join(dir, probe.basename)
		s.Require().NoError(os.Mkdir(req.SourceDir, 0o700))
	}
	doc, err := json.Marshal(
		map[string]string{"image": "base:test", "workspaceFolder": probe.declared},
	)
	s.Require().NoError(err)
	s.Require().
		NoError(os.WriteFile(filepath.Join(req.SourceDir, req.DevcontainerPath), doc, 0o600))
	err = prepareThenRun(s.T(), f.eng, req)
	var refusal *spawnpolicy.Refusal
	s.Require().ErrorAs(err, &refusal)
	if probe.reason == "" {
		s.Equal(spawnpolicy.ReasonWorkspaceFolder, refusal.Reason)
		s.Equal("workspaceFolder", refusal.Field)
	} else {
		s.Equal(probe.reason, refusal.Reason)
	}
	sessions, err := s.store.List()
	s.Require().NoError(err)
	s.Empty(sessions)
	s.Empty(s.events())
	s.Empty(f.channels.log)
	s.Empty(f.provider.spec)
}

func (s *EngineSuite) TestRunWithSpecRejectsZeroBeforeAdmission() {
	f := s.setupRun()
	_, err := f.eng.RunWithSpec(s.T().Context(), runKey, noopJob, specbuild.Built{})
	s.Require().ErrorContains(err, "requires a prepared spawn spec")
	sessions, err := s.store.List()
	s.Require().NoError(err)
	s.Empty(sessions)
	s.Empty(s.events())
	s.Empty(f.channels.log)
}

func (s *EngineSuite) TestRunWithSpecRefusesNilJobBeforeAdmission() {
	f := s.setupRun()
	dir := s.T().TempDir()
	req := specbuild.Request{
		WorkspaceRoot: dir, SourceDir: dir, Home: s.T().TempDir(),
		DevcontainerPath: runConfigName,
		Egress:           &provider.EgressSpec{Image: sidecarImage},
	}
	data := []byte(`{"image":"base:test"}`)
	s.Require().NoError(os.WriteFile(filepath.Join(dir, req.DevcontainerPath), data, 0o600))
	built, err := specbuild.Prepare(s.T().Context(), req, testImageResolver(resolvedRunImage))
	s.Require().NoError(err)
	s.NotPanics(func() {
		_, err = f.eng.RunWithSpec(s.T().Context(), runKey, nil, built)
	})
	s.Require().ErrorContains(err, "requires channels")
	sessions, err := s.store.List()
	s.Require().NoError(err)
	s.Empty(sessions)
	s.Empty(s.events())
	s.Empty(f.channels.log)
	s.Empty(f.provider.spec)
}

type testImageResolver string

func (r testImageResolver) Resolve(
	context.Context,
	specbuild.ImageRequest,
) (specbuild.ImageInfo, error) {
	return specbuild.ImageInfo{ID: string(r)}, nil
}

func noopJob(context.Context, string) error { return nil }
