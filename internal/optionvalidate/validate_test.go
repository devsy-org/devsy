package optionvalidate

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

type OptionValidateSuite struct {
	suite.Suite
}

func TestOptionValidateSuite(t *testing.T) {
	suite.Run(t, new(OptionValidateSuite))
}

func (s *OptionValidateSuite) TestValidatePattern() {
	const alnumPattern = `^[a-z0-9]+$`

	s.NoError(ValidatePattern("opt", "anything", PatternRule{}))
	s.NoError(ValidatePattern("opt", "abc123", PatternRule{Pattern: alnumPattern}))

	err := ValidatePattern("opt", "BAD!", PatternRule{
		Pattern: alnumPattern,
		Message: "lowercase alphanumeric only",
	})
	s.Require().Error(err)
	s.Equal("lowercase alphanumeric only", err.Error())

	err = ValidatePattern("opt", "BAD!", PatternRule{Pattern: alnumPattern})
	s.Require().Error(err)
	s.Contains(err.Error(), `has to match the following regEx: `+alnumPattern)

	err = ValidatePattern("opt", "x", PatternRule{Pattern: `[invalid`})
	s.Error(err)
}

func (s *OptionValidateSuite) TestValidateEnum() {
	s.NoError(ValidateEnum("mode", "fast", nil))
	s.NoError(ValidateEnum("mode", "fast", []string{"fast", "slow"}))

	err := ValidateEnum("mode", "invalid", []string{"fast", "slow"})
	s.Require().Error(err)
	s.Contains(
		err.Error(),
		`invalid value "invalid" for option "mode", has to match one of the following values: [fast slow]`,
	)
}
