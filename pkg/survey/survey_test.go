package survey

import (
	"errors"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

type myString string

const (
	testInput     = "yes"
	customFailure = "custom failure"
	formatMessage = "invalid %s 100%"
)

func TestBuildValidatorRejectsNonStrings(t *testing.T) {
	tests := []struct {
		name  string
		input any
	}{
		{"int", 1},
		{"nil", nil},
		{"bytes", []byte("answer")},
		{"named string", myString("answer")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			validate := buildValidator(&QuestionOptions{
				ValidationFunc: func(string) error {
					calls++
					return nil
				},
			}, DefaultValidationRegexPattern)
			require.EqualError(t, validate(tt.input), "input was not a string")
			require.Zero(t, calls)
		})
	}
}

func TestBuildValidatorRegexMismatch(t *testing.T) {
	pattern := regexp.MustCompile("^yes$")
	tests := []struct {
		name    string
		message string
		want    string
	}{
		{"default message", "", "answer has to match pattern: " + pattern.String()},
		{"custom message", customFailure, customFailure},
		{"format verbs", formatMessage, formatMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			validate := buildValidator(&QuestionOptions{
				ValidationMessage: tt.message,
				ValidationFunc: func(string) error {
					calls++
					return nil
				},
			}, pattern)
			require.EqualError(t, validate("no"), tt.want)
			require.Zero(t, calls)
		})
	}
}

func TestBuildValidatorWithoutValidationFunc(t *testing.T) {
	tests := []struct {
		name    string
		pattern *regexp.Regexp
		input   string
	}{
		{"matching regex", regexp.MustCompile("^yes$"), testInput},
		{"default regex empty input", DefaultValidationRegexPattern, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validate := buildValidator(&QuestionOptions{}, tt.pattern)
			require.NoError(t, validate(tt.input))
		})
	}
}

func TestBuildValidatorCallsValidationFunc(t *testing.T) {
	calls := 0
	var received string
	validate := buildValidator(&QuestionOptions{
		ValidationFunc: func(value string) error {
			calls++
			received = value
			return nil
		},
	}, regexp.MustCompile("^yes$"))
	require.NoError(t, validate(testInput))
	require.Equal(t, 1, calls)
	require.Equal(t, testInput, received)
}

func TestBuildValidatorMessageDoesNotFailPassingValidationFunc(t *testing.T) {
	validate := buildValidator(&QuestionOptions{
		ValidationMessage: customFailure,
		ValidationFunc:    func(string) error { return nil },
	}, regexp.MustCompile("^yes$"))
	require.NoError(t, validate(testInput))
}

func TestBuildValidatorValidationFuncError(t *testing.T) {
	sentinel := errors.New("original failure")
	tests := []struct {
		name    string
		message string
		want    string
		same    bool
	}{
		{"original error", "", "original failure", true},
		{"custom message", customFailure, customFailure, false},
		{"format verbs", formatMessage, formatMessage, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validate := buildValidator(&QuestionOptions{
				ValidationMessage: tt.message,
				ValidationFunc:    func(string) error { return sentinel },
			}, DefaultValidationRegexPattern)
			err := validate("answer")
			require.EqualError(t, err, tt.want)
			if tt.same {
				require.Same(t, sentinel, err)
				require.ErrorIs(t, err, sentinel)
			} else {
				require.NotErrorIs(t, err, sentinel)
			}
		})
	}
}

func TestBuildValidatorReadsOptionsWhenCalled(t *testing.T) {
	params := &QuestionOptions{}
	validate := buildValidator(params, regexp.MustCompile("^yes$"))
	require.NoError(t, validate(testInput))

	params.ValidationFunc = func(string) error { return errors.New("original failure") }
	require.EqualError(t, validate(testInput), "original failure")

	params.ValidationMessage = customFailure
	require.EqualError(t, validate(testInput), customFailure)
	require.EqualError(t, validate("no"), customFailure)
}

func TestBuildValidatorReusable(t *testing.T) {
	validate := buildValidator(&QuestionOptions{}, regexp.MustCompile("^yes$"))
	for _, tt := range []struct {
		name  string
		input string
		want  string
	}{
		{"first pass", testInput, ""},
		{"first failure", "no", "answer has to match pattern: ^yes$"},
		{"second pass", testInput, ""},
		{"second failure", "", "answer has to match pattern: ^yes$"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(tt.input)
			if tt.want == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.want)
			}
		})
	}
}
