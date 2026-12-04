package homebrew

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
)

type HomebrewSuite struct {
	suite.Suite
}

func TestHomebrewSuite(t *testing.T) {
	suite.Run(t, new(HomebrewSuite))
}

func (s *HomebrewSuite) TestFileSHA256() {
	path := filepath.Join(s.T().TempDir(), "artifact.bin")
	s.Require().NoError(os.WriteFile(path, []byte("hello"), 0o600))

	got, err := FileSHA256(path)
	s.Require().NoError(err)
	s.Equal("2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", got)
}

func (s *HomebrewSuite) TestRenderTemplateAndWritePublicFile() {
	rendered, err := RenderTemplate("sample", "version {{ .V }}", struct{ V string }{V: "1.2.3"})
	s.Require().NoError(err)
	s.Equal("version 1.2.3", rendered)

	out := filepath.Join(s.T().TempDir(), "devsy.rb")
	s.Require().NoError(WritePublicFile(out, rendered))
	// #nosec G304 -- reading temp fixture created by this test.
	got, err := os.ReadFile(out)
	s.Require().NoError(err)
	s.Equal("version 1.2.3", string(got))
}
