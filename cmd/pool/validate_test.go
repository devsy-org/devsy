package pool

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/stretchr/testify/suite"
)

const minimalPool = `apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata:
  name: demo
spec:
  source:
    repo: https://github.com/acme/api
  provider:
    name: docker
  agents:
    claude:
      command: [claude, -p]
`

type ValidateCmdSuite struct {
	suite.Suite
	dir string
}

func TestValidateCmdSuite(t *testing.T) {
	suite.Run(t, new(ValidateCmdSuite))
}

func (s *ValidateCmdSuite) SetupTest() {
	s.T().Setenv("DEVSY_UI", "")
	s.dir = s.T().TempDir()
}

func (s *ValidateCmdSuite) TestPlainOutput() {
	cmd := s.newCmd(minimalPool, output.ModePlain)
	var out bytes.Buffer
	s.Require().NoError(cmd.Run(&out))
	s.Contains(out.String(), "pool demo is valid")
	s.Contains(out.String(), "policy version: sha256:")
	s.Contains(out.String(), "config version: sha256:")
}

func (s *ValidateCmdSuite) TestJSONOutput() {
	cmd := s.newCmd(minimalPool, output.ModeJSON)
	var out bytes.Buffer
	s.Require().NoError(cmd.Run(&out))
	var got validateResult
	s.Require().NoError(json.Unmarshal(out.Bytes(), &got))
	s.Equal("demo", got.Name)
	s.Regexp(`^sha256:[0-9a-f]{64}$`, got.PolicyVersion)
	s.Regexp(`^sha256:[0-9a-f]{64}$`, got.ConfigVersion)
	s.NotEqual(got.PolicyVersion, got.ConfigVersion)
}

func (s *ValidateCmdSuite) TestOptionalSourceCheck() {
	s.T().Setenv("XDG_RUNTIME_DIR", "")
	cmd := s.newCmd(minimalPool, output.ModeJSON)
	var out bytes.Buffer
	s.Require().NoError(cmd.Run(&out))
	var plain validateResult
	s.Require().NoError(json.Unmarshal(out.Bytes(), &plain))
	s.NotContains(out.String(), "sourceChecked")
	s.NotContains(out.String(), "warnings")

	s.T().Chdir(s.dir)
	s.Require().NoError(os.WriteFile(".devcontainer.json", []byte(`{
		"image": "base:test", "runArgs": ["--memory", "256m"]
	}`), 0o600))
	cmd.CheckSource = "."
	out.Reset()
	s.Require().NoError(cmd.Run(&out))
	var got validateResult
	s.Require().NoError(json.Unmarshal(out.Bytes(), &got))
	s.True(got.SourceChecked)
	s.Equal(plain.PolicyVersion, got.PolicyVersion)
	s.Equal(plain.ConfigVersion, got.ConfigVersion)
	s.Require().Len(got.Warnings, 1)
	s.Contains(got.Warnings[0], "--memory is ignored")

	cmd.ResultFormat = output.ModePlain
	out.Reset()
	s.Require().NoError(cmd.Run(&out))
	s.Contains(out.String(), "warning: "+got.Warnings[0])
	s.Contains(out.String(), "No image was built")
}

func (s *ValidateCmdSuite) TestSourceCheckUsesPoolPath() {
	s.T().Setenv("XDG_RUNTIME_DIR", "")
	manifest := strings.Replace(
		minimalPool,
		"  provider:",
		"    devcontainerPath: ci.jsonc\n  provider:",
		1,
	)
	cmd := s.newCmd(manifest, output.ModeJSON)
	cmd.CheckSource = s.dir
	var out bytes.Buffer
	s.Require().
		NoError(os.WriteFile(filepath.Join(s.dir, ".devcontainer.json"), []byte(`{}`), 0o600))
	s.Require().ErrorContains(cmd.Run(&out), "devcontainerPath")
	s.Empty(out.String())
	path := filepath.Join(s.dir, "ci.jsonc")
	s.Require().NoError(os.WriteFile(path, []byte(`{"image":"base:test",}`), 0o600))
	s.Require().NoError(cmd.Run(&out))
	s.Contains(out.String(), `"sourceChecked":true`)
	s.NotContains(out.String(), "warnings")
}

func (s *ValidateCmdSuite) TestInvalidFileFails() {
	cmd := s.newCmd(minimalPool+"  unknownField: true\n", output.ModePlain)
	s.Require().ErrorContains(cmd.Run(&bytes.Buffer{}), "unknown field")
}

func (s *ValidateCmdSuite) TestMissingFileFails() {
	cmd := &ValidateCmd{
		GlobalFlags: &flags.GlobalFlags{ResultFormat: output.ModePlain},
		File:        filepath.Join(s.dir, "missing.yaml"),
	}
	s.Require().ErrorContains(cmd.Run(&bytes.Buffer{}), "read pool config")
}

func (s *ValidateCmdSuite) newCmd(content, mode string) *ValidateCmd {
	path := filepath.Join(s.dir, "pool.yaml")
	s.Require().NoError(os.WriteFile(path, []byte(content), 0o600))
	return &ValidateCmd{GlobalFlags: &flags.GlobalFlags{ResultFormat: mode}, File: path}
}
