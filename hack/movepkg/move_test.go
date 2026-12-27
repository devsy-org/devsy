package main

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

type MoveSuite struct {
	suite.Suite
	moved move
}

func TestMoveSuite(t *testing.T) {
	suite.Run(t, new(MoveSuite))
}

func (s *MoveSuite) SetupTest() {
	moved, err := newMove([]string{
		"pkg/port/port.go",
		"pkg/devcontainer/run.go",
		"pkg/devcontainer/config/config.go",
		"pkg/pool/audit/audit.go",
	}, []string{"pkg/port", "pkg/devcontainer/", "pkg/pool/audit"})
	s.Require().NoError(err)
	s.moved = moved
	s.moved.packages["pkg/devcontainer/config"] = false
}

func (s *MoveSuite) TestRewritesReferencesToMovedPackages() {
	for before, after := range map[string]string{
		"!**/pkg/pool/**":                           "!**/internal/pool/**",
		`"github.com/devsy-org/devsy/pkg/pool/"`:    `"github.com/devsy-org/devsy/internal/pool/"`,
		`"github.com/devsy-org/devsy/pkg/port"`:     `"github.com/devsy-org/devsy/internal/port"`,
		"- 'pkg/port/**'":                           "- 'internal/port/**'",
		"go test ./pkg/port":                        "go test ./internal/port",
		"[doc](../../pkg/devcontainer/run.go)":      "[doc](../../internal/devcontainer/run.go)",
		"- pkg/devcontainer/*.go":                   "- internal/devcontainer/*.go",
		"-X github.com/devsy-org/devsy/pkg/port.v=": "-X github.com/devsy-org/devsy/internal/port.v=",
	} {
		s.Equal(after, s.moved.rewrite(before))
	}
}

func (s *MoveSuite) TestLeavesOtherReferences() {
	for _, content := range []string{
		`"github.com/devsy-org/devsy/pkg/devcontainer/config"`,
		"- pkg/devcontainer/config/**",
		`"al.essio.dev/pkg/port"`,
		"- pkg/portal/**",
	} {
		s.Equal(content, s.moved.rewrite(content))
	}
}

func (s *MoveSuite) TestRejectsUnknownPackage() {
	_, err := newMove(nil, []string{"pkg/missing"})
	s.Require().Error(err)
}
