package dependencies

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	reportSchemaFile = "testdata/contracts/schema.json"
	reportSchemaID   = "https://devsy.sh/schemas/dependencies/report-v1.json"
	reportFixtureSet = "testdata/contracts/report_*.json"
	reportFixtureNum = 11

	reportSchemaColonShim = "/mise/shims/a:b"
)

func (s *reportValidationSuite) compileReportSchema() *jsonschema.Schema {
	s.T().Helper()
	raw, err := os.ReadFile(reportSchemaFile)
	s.Require().NoError(err)
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	s.Require().NoError(err)
	compiler := jsonschema.NewCompiler()
	s.Require().NoError(compiler.AddResource(reportSchemaID, document))
	schema, err := compiler.Compile(reportSchemaID)
	s.Require().NoError(err)
	return schema
}

func (s *reportValidationSuite) schemaError(schema *jsonschema.Schema, raw []byte) error {
	s.T().Helper()
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	s.Require().NoError(err)
	return schema.Validate(instance)
}

func (s *reportValidationSuite) requireSchemaValid(schema *jsonschema.Schema, report Report) {
	s.T().Helper()
	raw, err := json.Marshal(report)
	s.Require().NoError(err)
	s.Require().NoError(s.schemaError(schema, raw), string(raw))
}

func (s *reportValidationSuite) TestEveryBuiltInReportMatchesTheSchema() {
	schema := s.compileReportSchema()
	for _, test := range []struct {
		state  FileState
		reason string
	}{
		{FileExecutable, ""},
		{FileMissing, ""},
		{FileBrokenLink, ""},
		{FileNonregular, ""},
		{FileNonexecutable, ""},
		{FileInaccessible, LookupInaccessible},
		{FileDeferred, LookupInspectionDeferred},
	} {
		for _, origin := range []LookupOrigin{
			LookupExplicit, LookupExplicitEnv, LookupPATH, LookupReviewed,
		} {
			for _, binding := range []string{toolDocker, reportTestPodman, toolApple} {
				result := s.result(binding)
				s.observe(&result, ExecutableCandidate{
					Origin: origin, LexicalPath: reportTestPath, ResolvedPath: reportTestPath,
					State: test.state, ReasonCode: test.reason,
				})

				s.requireSchemaValid(schema, s.format(result, reportMetadata()))
			}
		}
	}
	s.requireSchemaValid(schema, s.format(s.result(reportTestKubernetes), reportMetadata()))
}

func (s *reportValidationSuite) TestDisabledExecutableLookupMatchesExistingSchema() {
	schema := s.compileReportSchema()
	for _, binding := range []string{toolDocker, reportTestPodman, toolApple} {
		result := s.result(binding)
		item := &result.Requirements[0]
		item.ExecutableLookupDisabled = true
		item.Availability, item.ReasonCode = surveyUnknown, surveyPolicyBlocked
		report := s.format(result, reportMetadata())
		s.Equal(surveyUnknown, report.Availability)
		s.Empty(report.Items[0].Candidates)
		s.Contains(report.Message, "Executable lookup is disabled")
		s.requireSchemaValid(schema, report)

		item.ExecutableLookupDisabled = false
		s.EqualError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()), reportInvalid)
		item.ExecutableLookupDisabled = true
		item.Availability = surveyMissing
		s.EqualError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()), reportInvalid)
		item.Availability = surveyUnknown
		item.Candidates = []ExecutableCandidate{{Origin: LookupPATH, State: FileExecutable}}
		s.EqualError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()), reportInvalid)
	}
}

func (s *reportValidationSuite) TestLauncherAndSuppressedReportsMatchTheSchema() {
	schema := s.compileReportSchema()
	launcher := ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: reportTestShim, ResolvedPath: reportTestShim,
		State: FileExecutable, Launcher: true, ReasonCode: LookupIndirectLauncher,
	}
	result := s.result(toolApple)
	s.observe(&result, launcher)
	s.requireSchemaValid(schema, s.format(result, reportMetadata()))

	launcher.LexicalPath, launcher.ResolvedPath = reportSchemaColonShim, reportSchemaColonShim
	s.observe(&result, launcher)
	suppressed := s.format(result, reportMetadata())
	s.Empty(suppressed.Items[0].Candidates)
	s.requireSchemaValid(schema, suppressed)
}

func (s *reportValidationSuite) TestAnEmptyExplicitPathMatchesTheSchema() {
	schema := s.compileReportSchema()
	for _, state := range []FileState{FileMissing, FileExecutable} {
		result := s.result(toolDocker)
		s.observe(&result, ExecutableCandidate{Origin: LookupExplicit, State: state})

		report := s.format(result, reportMetadata())

		s.Require().Len(report.Items[0].Candidates, 1)
		s.Empty(report.Items[0].Candidates[0].LexicalPath)
		s.requireSchemaValid(schema, report)
	}
}

func (s *reportValidationSuite) TestEveryHostFactMatchesTheSchema() {
	schema := s.compileReportSchema()
	for _, goos := range reportOperatingSystems {
		for _, goarch := range reportArchitectures {
			for _, capability := range reportVirtualization {
				result, metadata := s.result(toolDocker), reportMetadata()
				result.Host = SurveyHost{
					GOOS: goos, GOARCH: goarch, VirtualizationCapability: capability,
				}
				metadata.VirtualizationCapability = capability

				s.requireSchemaValid(schema, s.format(result, metadata))
			}
		}
	}
}

func (s *reportValidationSuite) TestEveryFixtureMatchesTheSchema() {
	schema := s.compileReportSchema()
	fixtures, err := filepath.Glob(reportFixtureSet)
	s.Require().NoError(err)
	s.Require().Len(fixtures, reportFixtureNum)
	for _, fixture := range fixtures {
		raw, err := os.ReadFile(filepath.Clean(fixture))
		s.Require().NoError(err)

		s.Require().NoError(s.schemaError(schema, raw), fixture)
	}
}

type reportSchemaEnum struct {
	Enum []string `json:"enum"`
}

type reportSchemaDefs struct {
	ReasonCode reportSchemaEnum `json:"reasonCode"`
}

type reportSchemaDocument struct {
	Defs reportSchemaDefs `json:"$defs"`
}

func (s *reportValidationSuite) TestTheSchemaListsEveryReasonCodeAReportCanCarry() {
	raw, err := os.ReadFile(reportSchemaFile)
	s.Require().NoError(err)
	var document reportSchemaDocument
	s.Require().NoError(json.Unmarshal(raw, &document))
	for _, code := range []string{
		surveyPolicyBlocked, surveyVersionUnknown, LookupMissing, LookupInaccessible,
		LookupIndirectLauncher, reportTestIncomplete, LookupInvalidPath, surveyPlatformUnsupported,
	} {
		s.Contains(document.Defs.ReasonCode.Enum, code)
	}
}
