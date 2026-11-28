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
		"combining mark":   "/tools/e\u0301docker",
		"enclosing mark":   "/tools/d\u20ddocker",
		"cyrillic letter":  "/tools/d\u043ecker",
		"greek letter":     "/tools/\u03bfdocker",
		"script scheme":    "javascript:alert(1)",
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
		"/Users/\u5f20\u4e09/bin/docker", "/Users/caf\u00e9/bin/docker", "/tools/docker:v1/docker",
		"/Users/me/My Tools/docker", `C:\tools\docker.exe`, `\\server\tools\docker.exe`,
		"/tools/a=b/docker", "/tools/node@20:beta/docker",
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

func (s *reportValidationSuite) TestEveryLinkableSchemeIsOmitted() {
	for _, scheme := range []string{
		"javascript:", "data:", "vbscript:", "file:", "http:", "https:", "ftp:", "mailto:",
		"ssh:", "tel:", "blob:", "about:",
	} {
		for _, path := range []string{scheme + "x", "/tools/" + strings.ToUpper(scheme) + "x"} {
			report := s.formatPaths(path, "", productionReportMetadata())

			s.Empty(report.Items[0].Candidates, path)
		}
	}
}
