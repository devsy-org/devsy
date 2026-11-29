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
		"isolate":        "/tools/a\u2066b",
		"zero width":     "/tools/a\u200bb",
		"joiner":         "/tools/a\u200db",
		"byte order":     "/tools/a\ufeffb",
		"soft hyphen":    "/tools/a\u00adb",
		"hangul filler":  "/tools/a\u3164b",
		"halfwidth fill": "/tools/a\uffa0b",
		"choseong fill":  "/tools/a\u115fb",
		"jungseong fill": "/tools/a\u1160b",
		"braille blank":  "/tools/a\u2800b",
		"object mark":    "/tools/a\ufffcb",
		"latin joiner":   "/tools/doc\u200cker",
		"math joiner":    "/tools/\U0001d41a\u200c\U0001d428/docker",
		"unassigned":     "/tools/a\u2065b",
		"noncharacter":   "/tools/a\ufdd0b",
		"plane end":      "/tools/a\U0001ffffb",
		"specials":       "/tools/a\ufff0b",
		"specials end":   "/tools/a\ufff8b",
		"tag zero":       "/tools/a\U000e0000b",
		"tag letter":     "/tools/a\U000e0041b",
		"tag block end":  "/tools/a\U000e00ffb",
		"after selector": "/tools/a\U000e01f0b",
		"last ignorable": "/tools/a\U000e0fffb",
		"joiner at end":  "/tools/\u0645\u200c",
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
		"/Users/\u0645\u06cc\u200c\u062e\u0648\u0627\u0647/docker",
		"/Users/\u8fbb\U000e0100/docker", "/Users/\u8fbb\U000e01ef/docker",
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
	supported := s.unsupportedHost(toolApple, "linux", reportTestAMD64)
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(supported, reportMetadata()))

	for name, host := range map[string][2]string{
		"unknown OS":           {reportTestFreeBSD, reportTestAMD64},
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

func (s *reportValidationSuite) missingCandidates(count int, path func(int) string) SurveyResult {
	candidates := make([]ExecutableCandidate, count)
	for i := range candidates {
		candidates[i] = ExecutableCandidate{
			Origin:      LookupPATH,
			State:       FileMissing,
			LexicalPath: path(i),
		}
	}
	result := s.result(toolDocker)
	s.observe(&result, candidates...)
	return result
}

func (s *reportValidationSuite) TestCandidateCountBoundary() {
	short := func(i int) string { return fmt.Sprintf("/c/%03d", i) }

	at := s.missingCandidates(maxReportCandidates, short)
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(at, reportMetadata()))
	report := s.format(at, reportMetadata())
	s.Len(report.Items[0].Candidates, maxReportCandidates)
	s.reject(s.missingCandidates(maxReportCandidates+1, short), reportMetadata())
}

func (s *reportValidationSuite) TestPathByteBudgetBoundary() {
	long := func(i int) string {
		return fmt.Sprintf("/%04d", i) + strings.Repeat("x", maxReportPathLength-5)
	}
	full := maxReportPathBytes / maxReportPathLength

	s.Require().NoError(s.catalog.ValidatePassiveSurvey(
		s.missingCandidates(full, long), reportMetadata(),
	))
	over := s.missingCandidates(full+1, func(i int) string {
		if i == full {
			return "/"
		}
		return long(i)
	})
	s.reject(over, reportMetadata())

	paired := s.missingCandidates(full/2, long)
	for i := range paired.Requirements[0].Candidates {
		paired.Requirements[0].Candidates[i].ResolvedPath = long(i + 1000)
	}
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(paired, reportMetadata()))
	extra := s.missingCandidates(full/2+1, long)
	for i := range extra.Requirements[0].Candidates {
		extra.Requirements[0].Candidates[i].ResolvedPath = long(i + 1000)
	}
	extra.Requirements[0].Candidates[full/2].ResolvedPath = ""
	extra.Requirements[0].Candidates[full/2].LexicalPath = "/"
	s.reject(extra, reportMetadata())
}
