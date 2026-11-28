package dependencies

import (
	"encoding/json"
	"time"
)

const (
	reportTestIgnored    = "ignored-private-fragment"
	reportTestIncomplete = "dependency_incomplete"
)

func reportZonedMetadata() PassiveReportMetadata {
	metadata := reportMetadata()
	metadata.EvaluatedAt = time.Date(
		2026, time.October, 19, 12, 30, 40, 123, time.FixedZone("offset", -21600),
	)
	return metadata
}

func (s *reportValidationSuite) format(result SurveyResult, metadata PassiveReportMetadata) Report {
	s.T().Helper()
	report, err := s.catalog.FormatPassiveReport(result, metadata)
	s.Require().NoError(err)
	return report
}

func (s *reportValidationSuite) TestFormattingRefusesWhatValidationRefuses() {
	for _, catalog := range []*Catalog{nil, {}, {hash: "fabricated"}} {
		report, err := catalog.FormatPassiveReport(s.result(toolDocker), reportMetadata())
		s.EqualError(err, reportInvalid)
		s.Equal(Report{}, report)
	}
	result := s.result(toolDocker)
	result.Executed = true
	report, err := s.catalog.FormatPassiveReport(result, reportMetadata())
	s.EqualError(err, reportInvalid)
	s.Equal(Report{}, report)
}

func (s *reportValidationSuite) TestBindingsAndExplicitMetadata() {
	for _, binding := range []string{
		toolDocker, reportTestPodman, toolApple, reportTestKubernetes,
	} {
		result := s.result(binding)
		report := s.format(result, reportZonedMetadata())
		s.Equal(map[string]string{
			toolDocker: "Docker", reportTestPodman: "Podman", toolApple: "Apple Container",
			reportTestKubernetes: "Kubernetes configuration",
		}[binding], report.Items[0].DisplayName)
		s.Equal(binding, report.Target.ProviderType)
		s.Equal("internal:"+binding, report.Target.ProviderSourceID)
		s.Equal(result.Target.ProviderName, report.Target.ProviderName)
		s.Equal(result.Target.ContextName, report.Target.ContextName)
		s.Equal(result.Target.ConfigRevision, report.Target.ConfigRevision)
		s.Equal(result.Target.ProviderConfigRevision, report.Target.ProviderConfigRevision)
		s.Equal("2026-10-19T18:30:40.000000123Z", report.Target.EvaluatedAt)
		s.Equal("not_required", report.Host.VirtualizationCapability)
		s.Empty(report.Actions)
		s.NotNil(report.Actions)
		s.NotNil(report.Items[0].Candidates)
	}
}

func (s *reportValidationSuite) TestHostFactsAreExplicitAndPreserved() {
	for _, goos := range reportOperatingSystems {
		for _, goarch := range reportArchitectures {
			for _, capability := range reportVirtualization {
				result, metadata := s.result(toolDocker), reportMetadata()
				result.Host = SurveyHost{
					GOOS: goos, GOARCH: goarch, VirtualizationCapability: capability,
				}
				metadata.VirtualizationCapability, metadata.OSVersion = capability, "15.2 (24C101)"
				report := s.format(result, metadata)
				s.Equal(goos, report.Host.GOOS)
				s.Equal(goarch, report.Host.GOARCH)
				s.Equal(capability, report.Host.VirtualizationCapability)
				s.Equal(metadata.OSVersion, report.Host.OSVersion)
			}
		}
	}
}

func (s *reportValidationSuite) TestEveryFileStateAndOrigin() {
	for _, test := range []struct {
		state        FileState
		reason       string
		availability string
		report       string
	}{
		{FileExecutable, "", surveyUnknown, surveyPolicyBlocked},
		{FileMissing, "", surveyMissing, LookupMissing},
		{FileBrokenLink, "", surveyIncomplete, reportTestIncomplete},
		{FileNonregular, "", surveyIncomplete, reportTestIncomplete},
		{FileNonexecutable, "", surveyIncomplete, reportTestIncomplete},
		{FileInaccessible, LookupInaccessible, surveyUnknown, surveyPolicyBlocked},
		{FileDeferred, LookupInspectionDeferred, surveyUnknown, surveyPolicyBlocked},
	} {
		for _, origin := range []LookupOrigin{
			LookupExplicit, LookupExplicitEnv, LookupPATH, LookupReviewed,
		} {
			result := s.result(toolDocker)
			s.observe(&result, ExecutableCandidate{
				Origin: origin, LexicalPath: reportTestPath, State: test.state,
				ReasonCode: test.reason,
			})
			report := s.format(result, reportMetadata())
			output := report.Items[0].Candidates[0]
			s.Equal(string(origin), output.SourceKind)
			explicit := origin == LookupExplicit || origin == LookupExplicitEnv
			s.Equal(explicit, output.OptionName == "DOCKER_PATH")
			s.True(explicit || output.OptionName == "")
			s.Equal(test.availability, output.Availability)
			s.Equal(test.report, output.ReasonCode)
			s.Equal(test.state == FileExecutable, output.Detail != "")
			s.Equal(test.report, report.ReasonCode)
			s.Equal(test.availability, report.Availability)
			s.False(output.Selected)
			s.False(output.Executed)
		}
	}
}

func (s *reportValidationSuite) TestAnIndirectLauncherIsAlwaysNamedOnItsCandidate() {
	launcher := ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: reportTestShim, ResolvedPath: reportTestShim,
		State: FileExecutable, Launcher: true, ReasonCode: LookupIndirectLauncher,
	}
	pathLauncher := launcher
	pathLauncher.Origin = LookupPATH
	deferred := ExecutableCandidate{
		Origin: LookupPATH, LexicalPath: "/usr/bin/container", State: FileDeferred,
		ReasonCode: LookupInspectionDeferred,
	}
	for name, test := range map[string]struct {
		candidates []ExecutableCandidate
		itemReason string
	}{
		"alone":             {[]ExecutableCandidate{launcher}, LookupIndirectLauncher},
		"before a deferred": {[]ExecutableCandidate{pathLauncher, deferred}, LookupIndirectLauncher},
		"after a deferred":  {[]ExecutableCandidate{deferred, pathLauncher}, surveyPolicyBlocked},
	} {
		result := s.result(toolApple)
		s.observe(&result, test.candidates...)

		report := s.format(result, reportMetadata())

		s.Equal(test.itemReason, report.ReasonCode, name)
		s.Equal(test.itemReason, report.Items[0].ReasonCode, name)
		s.Equal(surveyUnknown, report.Availability, name)
		shims := 0
		for _, candidate := range report.Items[0].Candidates {
			if candidate.SourceKind == reportIndirectLauncher {
				shims++
				s.Equal(LookupIndirectLauncher, candidate.ReasonCode, name)
			}
		}
		s.Equal(1, shims, name)
	}
}

func (s *reportValidationSuite) TestUnsupportedPolicyKeepsTheLauncherCandidate() {
	result := s.result(toolApple)
	result.Host = SurveyHost{GOOS: "linux", GOARCH: reportTestAMD64}
	result.PolicyReason = surveyPlatformUnsupported
	result.Requirements[0].PolicyReason = surveyPlatformUnsupported
	result.Requirements[0].Policy = surveyUnsupported
	s.observe(&result, ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: reportTestShim, ResolvedPath: reportTestShim,
		State: FileExecutable, Launcher: true, ReasonCode: LookupIndirectLauncher,
	})

	report := s.format(result, reportMetadata())

	s.Equal(surveyUnknown, report.Availability)
	s.Equal(surveyUnsupported, report.Policy)
	s.Equal(surveyPlatformUnsupported, report.ReasonCode)
	s.Equal(surveyPlatformUnsupported, report.Items[0].ReasonCode)
	s.Equal(reportIndirectLauncher, report.Items[0].Candidates[0].SourceKind)
	s.Equal(LookupIndirectLauncher, report.Items[0].Candidates[0].ReasonCode)
}

func (s *reportValidationSuite) TestInvalidExplicitWithoutCandidates() {
	result := s.result(toolDocker)
	result.Requirements[0].Availability = surveyUnknown
	result.Requirements[0].ReasonCode = LookupInvalidPath

	report := s.format(result, reportMetadata())

	s.Equal(LookupInvalidPath, report.ReasonCode)
	s.Empty(report.Items[0].Candidates)
}

func (s *reportValidationSuite) TestNoSliceAliasingOrAmbientEvidence() {
	result := s.result(toolDocker)
	result.Target.StoreID = reportTestIgnored
	result.Target.ProviderFingerprint = reportTestIgnored
	result.Host.NativeArchitecture = reportTestArm
	s.observe(&result, ExecutableCandidate{
		Origin: LookupPATH, State: FileExecutable, LexicalPath: reportTestPath,
		ResolvedPath: reportTestPath, Platform: reportTestIgnored, Identity: &FileObservation{},
	})
	first := s.format(result, reportMetadata())
	second := s.format(result, reportMetadata())
	first.Items[0].Candidates[0].LexicalPath = "mutated"
	first.Items[0].ID = "mutated"
	s.Equal(reportTestPath, result.Requirements[0].Candidates[0].LexicalPath)
	s.Equal(reportTestPath, second.Items[0].Candidates[0].LexicalPath)
	s.Equal(toolDocker, result.Requirements[0].Requirement.ToolID)
	encoded, err := json.Marshal(second)
	s.Require().NoError(err)
	for _, absent := range []string{
		"observation", "fileIdentity", "observedVersion", "selectedPair", "managedRecipe",
		"adapterVersion", "staleAgainstRevision", reportTestIgnored, `"platform"`, `:null`,
	} {
		s.NotContains(string(encoded), absent)
	}
}
