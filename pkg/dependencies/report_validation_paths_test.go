package dependencies

import (
	"fmt"
	"strings"
)

const (
	reportTestHomebrew = "/opt/homebrew/opt/node@20/bin/docker"
	reportTestUserInfo = "user:pw@"
)

// The redactor of the real command removes secrets. This one removes the two
// forms below, so a value that holds one fails the unchanged-text rule.
func reportSecretRedactor(value string) string {
	return strings.NewReplacer(reportTestPrivate, "", reportTestUserInfo, "").Replace(value)
}

func (s *reportValidationSuite) candidateWithPaths(lexical, resolved string) SurveyResult {
	result := s.result(toolDocker)
	s.observe(&result, ExecutableCandidate{
		Origin: LookupPATH, State: FileExecutable, LexicalPath: lexical, ResolvedPath: resolved,
	})
	return result
}

func (s *reportValidationSuite) TestUnsafeCandidatePathsAreRejectedWithoutRepair() {
	metadata := reportMetadata()
	metadata.Redact = reportSecretRedactor
	for name, value := range map[string]string{
		"huge":           "/" + strings.Repeat("x", 5<<20),
		"one over limit": "/" + strings.Repeat("x", maxReportPathLength),
		"newline":        "/tools/a\nb",
		"line separator": "/tools/a\u2028b",
		"paragraph":      "/tools/a\u2029b",
		"next line":      "/tools/a\u0085b",
		"nul":            "/tools/a\x00b",
		"bidi override":  "/tools/a\u202eb",
		"invalid UTF-8":  "/tools/" + string([]byte{0xff}),
		"url":            "https://host/docker",
		"url in path":    "/tools/https://host/docker",
		"user info":      "/tools/" + reportTestUserInfo + "host/docker",
		"private":        "/tools/" + reportTestPrivate,
	} {
		s.Run(name, func() {
			s.reject(s.candidateWithPaths(value, ""), metadata)
			s.reject(s.candidateWithPaths(reportTestPath, value), metadata)
			s.reject(s.candidateWithPaths(value, value), metadata)
		})
	}
}

func (s *reportValidationSuite) TestOrdinaryPathsAreAccepted() {
	limit := "/" + strings.Repeat("x", maxReportPathLength-1)
	for _, path := range []string{
		reportTestHomebrew, "/Users/me/My Tools/docker", `C:\Program Files\Docker\docker.exe`,
		"/tools/caf\u00e9/docker", "/tools/docker:v1,beta/docker", limit, "",
	} {
		metadata := reportMetadata()
		metadata.Redact = reportSecretRedactor

		s.Require().NoError(
			s.catalog.ValidatePassiveSurvey(s.candidateWithPaths(path, path), metadata), path,
		)
	}
}

func (s *reportValidationSuite) TestAllPathsOfAReportShareOneBudget() {
	build := func(count int) SurveyResult {
		candidates := make([]ExecutableCandidate, count)
		for i := range candidates {
			candidates[i] = ExecutableCandidate{
				Origin: LookupPATH, State: FileMissing,
				LexicalPath: fmt.Sprintf("/%04d", i) + strings.Repeat("x", maxReportPathLength-5),
			}
		}
		result := s.result(toolDocker)
		s.observe(&result, candidates...)
		return result
	}

	s.Require().NoError(s.catalog.ValidatePassiveSurvey(build(8), reportMetadata()))
	s.reject(build(maxReportPathBytes/maxReportPathLength+8), reportMetadata())
}

func (s *reportValidationSuite) TestAnUnknownHostIsRejectedEvenWhenItsPolicyAgrees() {
	supported := s.unsupportedHost(toolApple, "linux", "amd64")
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(supported, reportMetadata()))

	for name, host := range map[string][2]string{
		"unknown OS":           {reportTestFreeBSD, "amd64"},
		"unknown architecture": {"linux", "386"},
		"both unknown":         {reportTestFreeBSD, "386"},
	} {
		s.Run(name, func() {
			s.reject(s.unsupportedHost(toolApple, host[0], host[1]), reportMetadata())
		})
	}
}

func (s *reportValidationSuite) unsupportedHost(binding, goos, goarch string) SurveyResult {
	result := s.result(binding)
	result.Host.GOOS, result.Host.GOARCH = goos, goarch
	result.PolicyReason = surveyPlatformUnsupported
	item := &result.Requirements[0]
	item.Policy, item.PolicyReason = surveyUnsupported, surveyPlatformUnsupported
	return result
}

func (s *reportValidationSuite) TestALauncherWithNoReasonAnywhereIsRejected() {
	result := s.result(toolApple)
	s.observe(&result, ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: reportTestShim,
		State: FileExecutable, Launcher: true,
	})
	result.Requirements[0].ReasonCode = ""

	s.reject(result, reportMetadata())
}

func (s *reportValidationSuite) TestAnItemReasonOutsideTheClosedListIsRefused() {
	item := func(reason string) RequirementSurvey {
		return RequirementSurvey{
			Compatibility: surveyUnknown, Reachability: surveyNotChecked, ReasonCode: reason,
		}
	}
	for _, reason := range reportReasonCodes {
		s.True(validReportRequirementState(item(reason)), reason)
	}
	for _, reason := range []string{"", LookupInspectionDeferred, reportTestPrivate} {
		s.False(validReportRequirementState(item(reason)), reason)
	}
	s.Contains(reportReasonCodes, LookupInaccessible)
}
