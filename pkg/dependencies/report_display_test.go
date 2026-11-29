package dependencies

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/logging/redact"
)

const (
	reportTestSecret = "s3cr3t-" + "value-123"
	reportTestSafe   = "/safe/docker"
)

// The production redactor changes registered secrets and URL user info only.
func productionReportMetadata() PassiveReportMetadata {
	metadata := reportMetadata()
	redactor := redact.New(redact.Options{Environment: []string{"API_TOKEN=" + reportTestSecret}})
	metadata.Redact = func(value string) string { return diagnosticredact.Record(redactor, value) }
	return metadata
}

func (s *reportValidationSuite) formatPaths(
	lexical, resolved string,
	metadata PassiveReportMetadata,
) Report {
	s.T().Helper()
	return s.format(s.candidateWithPaths(lexical, resolved), metadata)
}

func (s *reportValidationSuite) TestPathsThatCouldMisleadAreOmittedNotRepaired() {
	for name, path := range map[string]string{
		"no-break space":   "/tools/\u00a0docker",
		"ideographic":      "/tools/\u3000docker",
		"private use":      "/tools/\ue000docker",
		"combining mark":   "/tools/d\u0301docker",
		"stacked marks":    "/tools/e\u0301\u0302\u0303docker",
		"enclosing mark":   "/tools/d\u20ddocker",
		"cyrillic letter":  "/tools/d\u043ecker",
		"greek letter":     "/tools/\u03bfdocker",
		"script scheme":    "javascript:alert(1)",
		"markdown link":    "/tmp/[x](javascript:alert(1))/docker",
		"angle brackets":   "/tmp/<javascript:alert(1)>/docker",
		"parentheses":      "/tmp/(javascript:alert(1))/docker",
		"assignment":       "/tmp/x=javascript:alert(1)/docker",
		"markdown data":    "/tmp/[x](data:text/html,x)/docker",
		"app scheme":       "/tmp/vscode:x/docker",
		"devanagari":       "/Users/\u0915\u094d\u0937/bin/docker",
		"han with latin":   "/Users/\u9879\u76eeapp/docker",
		"stream name":      "/tools/docker.exe:stream",
		"inner drive":      "/tools/C:/docker",
		"double drive":     "C:C:\\docker.exe",
		"file scheme":      "file:/etc/passwd",
		"scheme after gap": "/tools/ JavaScript:x",
		"upper case":       "DATA:text/html,x",
		"mail scheme":      "/tools/mailto:ops/docker",
		"user info":        "user:pw@host/x",
		"windows user":     `C:\tools\user:pw@host\docker.exe`,
		"token":            "/tools/token=abc123/bin",
		"mixed case key":   "/tools/API_Password=hunter2/docker",
	} {
		for _, resolved := range []bool{false, true} {
			s.Run(fmt.Sprintf("%s resolved=%t", name, resolved), func() {
				lexical, other := path, ""
				if resolved {
					lexical, other = reportTestSafe, path
				}

				report := s.formatPaths(lexical, other, productionReportMetadata())

				s.Equal(surveyUnknown, report.Availability)
				s.Equal(surveyPolicyBlocked, report.ReasonCode)
				s.Empty(report.Items[0].Candidates)
				encoded, err := json.Marshal(path)
				s.Require().NoError(err)
				output, err := json.Marshal(report)
				s.Require().NoError(err)
				s.NotContains(string(output), strings.Trim(string(encoded), `"`))
			})
		}
	}
}

func (s *reportValidationSuite) TestOrdinaryPathsAreReportedAsWritten() {
	for _, path := range []string{
		"/opt/homebrew/opt/node@20/bin/docker", "/Users/\u0418\u0432\u0430\u043d/bin/docker",
		"/Users/\u5f20\u4e09/bin/docker", "/Users/caf\u00e9/bin/docker", "/Users/cafe\u0301/bin/docker",
		"/Users/me/My Tools/docker", `C:\tools\docker.exe`, `\\server\tools\docker.exe`,
		"/tools/a=b/docker", "C:/tools/docker.exe", "c:/tools/docker.exe", `\\?\C:\tools\docker.exe`,
		`C:\tools\auth\a=b\docker.exe`, "/tools/auth/a=b/docker",
	} {
		report := s.formatPaths(path, path, productionReportMetadata())

		s.Require().Len(report.Items[0].Candidates, 1, path)
		s.Equal(path, report.Items[0].Candidates[0].LexicalPath)
		s.Equal(path, report.Items[0].Candidates[0].ResolvedPath)
		s.Equal(surveyUnknown, report.Availability, path)
	}
}

func (s *reportValidationSuite) TestTheProductionRedactorRefusesWhatItChanges() {
	for _, path := range []string{
		"/tools/" + reportTestSecret + "/docker", "https://user:pw@host/docker",
	} {
		s.reject(s.candidateWithPaths(path, ""), productionReportMetadata())
		s.reject(s.candidateWithPaths(reportTestSafe, path), productionReportMetadata())
	}
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(
		s.candidateWithPaths(
			"/opt/homebrew/opt/node@20/bin/docker",
			"",
		),
		productionReportMetadata(),
	))
}

func (s *reportValidationSuite) TestAnEncodedReportEscapesHostilePaths() {
	for _, path := range []string{
		"/tools/<img src=x onerror=alert(1)>/docker", `/tools/"quoted"/docker`, "/tools/a&b/docker",
		"/tools/`tick`/docker", "/tools/[x](y)/docker", `C:\tools\"q"\docker.exe`,
		"/tools/*bold*/docker",
	} {
		report := s.formatPaths(path, path, productionReportMetadata())
		s.Require().Len(report.Items[0].Candidates, 1, path)

		encoded, err := json.Marshal(report)
		s.Require().NoError(err)

		s.NotContains(string(encoded), "<", path)
		s.NotContains(string(encoded), ">", path)
		s.NotContains(string(encoded), "&", path)
		var decoded Report
		s.Require().NoError(json.Unmarshal(encoded, &decoded))
		s.Equal(path, decoded.Items[0].Candidates[0].LexicalPath)
	}
}

func (s *reportValidationSuite) TestAnyColonOutsideADrivePrefixIsOmitted() {
	for _, scheme := range []string{
		"javascript", "data", "vbscript", "file", "http", "https", "ftp", "mailto", "ssh", "tel",
		"blob", "about", "vscode", "slack", "intent", "sms", "ms-msdt", "search-ms", "view-source",
	} {
		for _, path := range []string{
			scheme + ":x", "/tools/" + scheme + ":x/docker", "/tools/[x](" + scheme + ":x)/docker",
			"/tools/<" + strings.ToUpper(scheme) + ":x>/docker",
		} {
			report := s.formatPaths(path, "", productionReportMetadata())

			s.Empty(report.Items[0].Candidates, path)
		}
	}
}

func (s *reportValidationSuite) TestASuppressedLauncherNeverNamesItsReasonOnTheItem() {
	result := s.result(toolApple)
	s.observe(&result, ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: "/mise/shims/a:b", State: FileExecutable,
		Launcher: true, ReasonCode: LookupIndirectLauncher,
	})
	s.Require().Equal(LookupIndirectLauncher, result.Requirements[0].ReasonCode)

	report := s.format(result, productionReportMetadata())

	s.Empty(report.Items[0].Candidates)
	s.Equal(surveyUnknown, report.Availability)
	s.Equal(surveyPolicyBlocked, report.ReasonCode)
	s.Equal(surveyPolicyBlocked, report.Items[0].ReasonCode)
}

func (s *reportValidationSuite) TestSensitiveKeysAreSplitOnBothSeparators() {
	for path, kept := range map[string]bool{
		`C:\tools\token=abc\docker.exe`:  false,
		"/tools/token=abc/docker":        false,
		`C:\tools\auth\a=b\docker.exe`:   true,
		"/tools/auth/a=b/docker":         true,
		`C:\tools\a=b\auth\docker.exe`:   true,
		`C:\tools\a=b\password=x\docker`: false,
	} {
		report := s.formatPaths(path, "", productionReportMetadata())

		s.Equal(kept, len(report.Items[0].Candidates) == 1, path)
	}
}
