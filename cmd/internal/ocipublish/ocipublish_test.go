package ocipublish

import (
	"bytes"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/stretchr/testify/suite"
)

type OCIPublishSuite struct {
	suite.Suite
}

func TestOCIPublishSuite(t *testing.T) {
	suite.Run(t, new(OCIPublishSuite))
}

func (s *OCIPublishSuite) TestNewCmdRegistersRequiredFlags() {
	cmd := NewCmd(Spec{
		Kind:           "template",
		Short:          "short desc",
		TargetUsage:    "target usage",
		NamespaceUsage: "ns usage",
	})

	s.Equal("publish", cmd.Use)
	s.Equal("short desc", cmd.Short)
	s.NotNil(cmd.Flags().Lookup(names.Target))
	s.NotNil(cmd.Flags().Lookup(names.Registry))
	s.NotNil(cmd.Flags().Lookup(names.Namespace))
	s.Equal("ghcr.io", cmd.Flags().Lookup(names.Registry).DefValue)
}

func (s *OCIPublishSuite) TestRunPropagatesValidationError() {
	dir := s.T().TempDir()
	wantErr := errors.New("bad metadata")

	var out bytes.Buffer
	err := Run(
		&Flags{Target: dir, Registry: "ghcr.io", Namespace: "org/ns"},
		Spec{
			Kind: "feature",
			Validate: func(string) (Metadata, error) {
				return Metadata{}, wantErr
			},
		},
		&out,
	)

	s.ErrorIs(err, wantErr)
	s.Empty(out.String())
}
