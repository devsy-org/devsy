package dependencies

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

const (
	reportTestShim       = "/mise/shims/container"
	reportTestFreeBSD    = "freebsd"
	reportTestPath       = "/tools/docker"
	reportTestOther      = "other"
	reportTestUnreviewed = "unreviewed secret"
	reportTestPodman     = "podman"
	reportTestKubernetes = "kubernetes"
	reportTestPrivate    = "private-fragment"
	reportTestArm        = "arm64"
	reportTestAMD64      = "amd64"
)

type reportValidationSuite struct {
	suite.Suite
	catalog *Catalog
}

func TestReportValidation(t *testing.T) { suite.Run(t, new(reportValidationSuite)) }

func (s *reportValidationSuite) SetupTest() {
	var err error
	s.catalog, err = LoadCatalog()
	s.Require().NoError(err)
}

func reportMetadata() PassiveReportMetadata {
	return PassiveReportMetadata{
		EvaluatedAt:              time.Date(2026, time.October, 19, 12, 30, 40, 123, time.UTC),
		VirtualizationCapability: "not_required",
		Redact:                   func(value string) string { return value },
	}
}

func (s *reportValidationSuite) TestEveryBuiltInBindingIsAccepted() {
	for _, binding := range []string{toolDocker, reportTestPodman, toolApple, reportTestKubernetes} {
		s.Require().NoError(
			s.catalog.ValidatePassiveSurvey(s.result(binding), reportMetadata()), binding,
		)
	}
}

func (s *reportValidationSuite) TestForgedSurveyInputsRejected() {
	mutations := map[string]func(*SurveyResult){
		"catalog ID":           func(r *SurveyResult) { r.CatalogID = surveyUnknown },
		"catalog hash":         func(r *SurveyResult) { r.CatalogHash = surveyUnknown },
		"unknown binding":      func(r *SurveyResult) { r.BindingID = "custom" },
		"external binding":     func(r *SurveyResult) { r.BindingID = toolMicrosandbox },
		"unverified":           func(r *SurveyResult) { r.ContractVerified = false },
		"adapter":              func(r *SurveyResult) { r.AdapterStatus = "forged_adapter_qualification" },
		"executed":             func(r *SurveyResult) { r.Executed = true },
		"managed install":      func(r *SurveyResult) { r.ManagedCapabilities.Install = true },
		"managed select":       func(r *SurveyResult) { r.ManagedCapabilities.Select = true },
		"managed remove":       func(r *SurveyResult) { r.ManagedCapabilities.Remove = true },
		"managed update":       func(r *SurveyResult) { r.ManagedCapabilities.Update = true },
		"missing requirement":  func(r *SurveyResult) { r.Requirements = nil },
		"second requirement":   func(r *SurveyResult) { r.Requirements = append(r.Requirements, r.Requirements[0]) },
		"tool":                 func(r *SurveyResult) { r.Requirements[0].Requirement.ToolID = reportTestPodman },
		"purpose":              func(r *SurveyResult) { r.Requirements[0].Requirement.Purpose = reportTestOther },
		"requirement scope":    func(r *SurveyResult) { r.Requirements[0].Requirement.Scope = "guest" },
		"required for":         func(r *SurveyResult) { r.Requirements[0].Requirement.RequiredFor[0] = reportTestOther },
		"executable option":    func(r *SurveyResult) { r.Requirements[0].Requirement.ExecutableOption = "OTHER" },
		"configuration option": func(r *SurveyResult) { r.Requirements[0].Requirement.ConfigurationOption = "OTHER" },
		"probe ID":             func(r *SurveyResult) { r.Requirements[0].Requirement.ProbeID = reportTestOther },
		"guidance":             func(r *SurveyResult) { r.Requirements[0].Requirement.GuidanceID = reportTestOther },
		"backend":              func(r *SurveyResult) { r.Requirements[0].Requirement.WhenImageBackend = reportTestOther },
		"policy reason":        func(r *SurveyResult) { r.PolicyReason = reportTestUnreviewed },
		"item policy reason":   func(r *SurveyResult) { r.Requirements[0].PolicyReason = reportTestUnreviewed },
		"item policy":          func(r *SurveyResult) { r.Requirements[0].Policy = "managed_selected" },
		"item executed":        func(r *SurveyResult) { r.Requirements[0].Executed = true },
		"compatible":           func(r *SurveyResult) { r.Requirements[0].Compatibility = "compatible" },
		"reachability":         func(r *SurveyResult) { r.Requirements[0].Reachability = "reachable" },
		"availability":         func(r *SurveyResult) { r.Requirements[0].Availability = "available" },
		"reason":               func(r *SurveyResult) { r.Requirements[0].ReasonCode = reportTestUnreviewed },
	}
	for name, mutate := range mutations {
		s.Run(name, func() {
			result := s.result(toolDocker)
			mutate(&result)
			s.reject(result, reportMetadata())
		})
	}
	for _, catalog := range []*Catalog{nil, {}, {hash: "fabricated"}} {
		s.EqualError(
			catalog.ValidatePassiveSurvey(s.result(toolDocker), reportMetadata()), reportInvalid,
		)
	}
}

func (s *reportValidationSuite) TestMalformedCandidateInputsRejected() {
	for name, mutate := range map[string]func(*ExecutableCandidate){
		"executed":         func(c *ExecutableCandidate) { c.Executed = true },
		"unknown state":    func(c *ExecutableCandidate) { c.State = surveyUnknown },
		"unknown origin":   func(c *ExecutableCandidate) { c.Origin = "managed_store" },
		"arbitrary reason": func(c *ExecutableCandidate) { c.ReasonCode = reportTestPrivate },
		"version reason":   func(c *ExecutableCandidate) { c.ReasonCode = surveyVersionUnknown },
	} {
		s.Run(name, func() {
			result := s.result(toolDocker)
			candidate := ExecutableCandidate{
				Origin: LookupPATH, State: FileMissing, LexicalPath: reportTestPath,
			}
			mutate(&candidate)
			result.Requirements[0].Candidates = []ExecutableCandidate{candidate}
			s.reject(result, reportMetadata())
		})
	}
	result := s.result(toolDocker)
	result.Requirements[0].Candidates = []ExecutableCandidate{
		{Origin: LookupExplicit, State: FileMissing, LexicalPath: reportTestPath},
		{Origin: LookupPATH, State: FileMissing, LexicalPath: "/fallback/docker"},
	}
	s.reject(result, reportMetadata())
	result = s.result(reportTestKubernetes)
	result.Requirements[0].Candidates = []ExecutableCandidate{
		{Origin: LookupPATH, State: FileMissing},
	}
	s.reject(result, reportMetadata())
}

func (s *reportValidationSuite) TestEveryFileStateAndOriginIsAccepted() {
	for _, state := range []FileState{
		FileExecutable, FileMissing, FileBrokenLink, FileNonregular,
		FileNonexecutable, FileInaccessible, FileDeferred,
	} {
		for _, origin := range []LookupOrigin{
			LookupExplicit, LookupExplicitEnv, LookupPATH, LookupReviewed,
		} {
			result := s.result(toolDocker)
			candidate := ExecutableCandidate{
				Origin:      origin,
				LexicalPath: reportTestPath,
				State:       state,
			}
			switch state {
			case FileDeferred:
				candidate.ReasonCode = LookupInspectionDeferred
			case FileInaccessible:
				candidate.ReasonCode = LookupInaccessible
			}
			s.observe(&result, candidate)

			s.Require().NoError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()))
		}
	}
}

func (s *reportValidationSuite) TestAnInaccessibleCandidateCarriesItsObservedReason() {
	for _, reason := range []string{LookupInaccessible, LookupInvalidPath} {
		result := s.result(toolDocker)
		s.observe(&result, ExecutableCandidate{
			Origin:      LookupPATH,
			LexicalPath: reportTestPath,
			State:       FileInaccessible,
			ReasonCode:  reason,
		})

		s.Require().NoError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()), reason)
	}
	result := s.result(toolDocker)
	s.observe(&result, ExecutableCandidate{
		Origin: LookupPATH, LexicalPath: reportTestPath, State: FileInaccessible,
		ReasonCode: reportTestPrivate,
	})
	s.reject(result, reportMetadata())
}

func (s *reportValidationSuite) TestAnUnknownFileStateAllowsNoReason() {
	for _, reason := range []string{"", LookupMissing, LookupInaccessible} {
		s.False(validReportCandidate(ExecutableCandidate{
			Origin: LookupPATH, State: FileState(surveyUnknown), ReasonCode: reason,
		}), reason)
	}
}

func (s *reportValidationSuite) TestTooManyCandidatesAreRejected() {
	result := s.result(toolDocker)
	candidates := make([]ExecutableCandidate, maxReportCandidates+1)
	for i := range candidates {
		candidates[i] = ExecutableCandidate{
			Origin:      LookupPATH,
			LexicalPath: reportTestPath + strings.Repeat("x", i),
			State:       FileMissing,
		}
	}
	s.observe(&result, candidates...)

	s.reject(result, reportMetadata())
}

func (s *reportValidationSuite) TestARedactorThatPanicsIsAnInvalidInput() {
	metadata := reportMetadata()
	metadata.Redact = func(string) string { panic("redactor failure") }

	s.NotPanics(func() {
		s.reject(s.result(toolDocker), metadata)
	})
}

func (s *reportValidationSuite) TestAnIndirectLauncherMustCarryItsReason() {
	launcher := ExecutableCandidate{
		Origin: LookupExplicitEnv, LexicalPath: reportTestShim,
		ResolvedPath: reportTestShim, State: FileExecutable, Launcher: true,
		ReasonCode: LookupIndirectLauncher,
	}
	result := s.result(toolApple)
	s.observe(&result, launcher)
	s.Require().Equal(surveyAvailable, result.Requirements[0].Availability)
	s.Equal(LookupIndirectLauncher, result.Requirements[0].ReasonCode)
	s.Require().NoError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()))

	for name, drop := range map[string]func(*SurveyResult){
		"candidate reason": func(r *SurveyResult) { r.Requirements[0].Candidates[0].ReasonCode = "" },
		"item reason": func(r *SurveyResult) {
			r.Requirements[0].ReasonCode = surveyObservationReason("", surveyAvailable)
		},
		"launcher flag": func(r *SurveyResult) { r.Requirements[0].Candidates[0].Launcher = false },
	} {
		s.Run(name, func() {
			dropped := s.result(toolApple)
			s.observe(&dropped, launcher)
			drop(&dropped)
			s.reject(dropped, reportMetadata())
		})
	}
}

func (s *reportValidationSuite) TestRequirementsAreComparedFieldByField() {
	expected := s.result("kubernetes").Requirements[0].Requirement
	s.True(sameReportRequirement(expected, expected))
	s.NotEmpty(expected.ConfigurationOption)
	other := expected
	other.ConfigurationOption = reportTestOther
	s.False(sameReportRequirement(other, expected))
}

func (s *reportValidationSuite) TestAnExplicitRequestNeverMixesOrigins() {
	for _, explicit := range []LookupOrigin{LookupExplicit, LookupExplicitEnv} {
		s.True(consistentReportOrigin(explicit, explicit))
		s.False(consistentReportOrigin(explicit, LookupPATH))
		s.False(consistentReportOrigin(explicit, LookupReviewed))
	}
	s.False(consistentReportOrigin(LookupExplicit, LookupExplicitEnv))
	s.True(consistentReportOrigin(LookupPATH, LookupReviewed))
	s.False(consistentReportOrigin(LookupPATH, LookupExplicit))
}

func (s *reportValidationSuite) TestAnEmptyLookupNeedsAReviewedPair() {
	for _, pair := range [][2]string{
		{surveyUnknown, LookupInvalidPath}, {surveyMissing, LookupMissing},
	} {
		result := s.result(toolDocker)
		result.Requirements[0].Availability, result.Requirements[0].ReasonCode = pair[0], pair[1]
		s.Require().NoError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()), pair[1])
	}
	for _, pair := range [][2]string{
		{surveyMissing, LookupInvalidPath},
		{surveyUnknown, LookupMissing},
		{surveyAvailable, LookupMissing},
		{surveyMissing, surveyPolicyBlocked},
	} {
		result := s.result(toolDocker)
		result.Requirements[0].Availability, result.Requirements[0].ReasonCode = pair[0], pair[1]
		s.reject(result, reportMetadata())
	}
}

func (s *reportValidationSuite) TestRequiredMetadataAndHostFactsRejected() {
	for name, mutate := range map[string]func(*SurveyResult){
		"context identity":           func(r *SurveyResult) { r.Target.ContextName = "" },
		"provider identity":          func(r *SurveyResult) { r.Target.ProviderName = "" },
		"config revision":            func(r *SurveyResult) { r.Target.ConfigRevision = "" },
		"provider revision":          func(r *SurveyResult) { r.Target.ProviderConfigRevision = "" },
		"empty OS":                   func(r *SurveyResult) { r.Host.GOOS = "" },
		"unknown OS":                 func(r *SurveyResult) { r.Host.GOOS = reportTestFreeBSD },
		"empty architecture":         func(r *SurveyResult) { r.Host.GOARCH = "" },
		"unknown architecture":       func(r *SurveyResult) { r.Host.GOARCH = "386" },
		"unknown native arch":        func(r *SurveyResult) { r.Host.NativeArchitecture = reportTestPrivate },
		"long native arch":           func(r *SurveyResult) { r.Host.NativeArchitecture = strings.Repeat("x", 4097) },
		"conflicting virtualization": func(r *SurveyResult) { r.Host.VirtualizationCapability = "kvm_available" },
	} {
		s.Run(name, func() {
			result := s.result(toolDocker)
			mutate(&result)
			s.reject(result, reportMetadata())
		})
	}
	for name, mutate := range map[string]func(*PassiveReportMetadata){
		"time": func(m *PassiveReportMetadata) { m.EvaluatedAt = time.Time{} },
		"invalid RFC3339 year": func(m *PassiveReportMetadata) {
			m.EvaluatedAt = time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC)
		},
		"redactor":               func(m *PassiveReportMetadata) { m.Redact = nil },
		"virtualization":         func(m *PassiveReportMetadata) { m.VirtualizationCapability = "" },
		"unknown virtualization": func(m *PassiveReportMetadata) { m.VirtualizationCapability = surveyUnknown },
		"long virtualization": func(m *PassiveReportMetadata) {
			m.VirtualizationCapability = strings.Repeat("x", 4097)
		},
		"unsafe OS version": func(m *PassiveReportMetadata) { m.OSVersion = "secret\nversion" },
	} {
		s.Run(name, func() {
			metadata := reportMetadata()
			mutate(&metadata)
			s.reject(s.result(toolDocker), metadata)
		})
	}
}

func (s *reportValidationSuite) TestNativeArchitectureMayDifferFromTheProcess() {
	result := s.result(toolDocker)
	result.Host.NativeArchitecture = reportTestArm
	result.Host.GOARCH = reportTestAMD64

	s.Require().NoError(s.catalog.ValidatePassiveSurvey(result, reportMetadata()))
}

func (s *reportValidationSuite) TestUnsafeIdentitiesAreRejectedWithoutRepair() {
	for _, value := range []string{
		" ", "name\nsecret", "line\u2028break", "para\u2029break",
		"https://host/provider", "file:/provider", "user:password@host",
		"provider@example", "next\u0085line",
		strings.Repeat("x", 4097), reportTestPrivate, "provider\u202e", string([]byte{0xff}),
	} {
		for _, field := range []string{"contextName", "provider", "config", "providerConfig", "osVersion"} {
			result, metadata := s.result(toolDocker), reportMetadata()
			metadata.Redact = func(value string) string {
				return strings.ReplaceAll(value, reportTestPrivate, "")
			}
			switch field {
			case "contextName":
				result.Target.ContextName = value
			case "provider":
				result.Target.ProviderName = value
			case "config":
				result.Target.ConfigRevision = value
			case "providerConfig":
				result.Target.ProviderConfigRevision = value
			case "osVersion":
				metadata.OSVersion = value
			}
			s.reject(result, metadata)
		}
	}
}

func (s *reportValidationSuite) reject(result SurveyResult, metadata PassiveReportMetadata) {
	s.T().Helper()
	s.EqualError(s.catalog.ValidatePassiveSurvey(result, metadata), reportInvalid)
}

func (s *reportValidationSuite) result(bindingID string) SurveyResult {
	var binding Binding
	for _, candidate := range s.catalog.document.Bindings {
		if candidate.ID == bindingID {
			binding = candidate
		}
	}
	s.Require().NotEmpty(binding.ID)
	requirement := binding.Requirements[0]
	requirement.RequiredFor = slices.Clone(requirement.RequiredFor)
	result := SurveyResult{
		Target: SurveyTarget{
			ContextName: "Work context", ProviderName: "Renamed installation",
			ConfigRevision: "snapshot-one", ProviderConfigRevision: "provider-two",
		},
		Host:             SurveyHost{GOOS: "darwin", GOARCH: reportTestArm},
		CatalogID:        s.catalog.ID(),
		CatalogHash:      s.catalog.Hash(),
		BindingID:        binding.ID,
		ContractVerified: true,
		AdapterStatus:    "not_applicable",
		PolicyReason:     reportRecipeUnqualified,
		Requirements: []RequirementSurvey{{
			Requirement:   requirement,
			Availability:  surveyMissing,
			Compatibility: surveyUnknown,
			Reachability:  surveyNotChecked,
			Policy:        surveyExternalOnly,
			PolicyReason:  reportRecipeUnqualified,
			ReasonCode:    LookupMissing,
		}},
	}
	if bindingID == reportTestKubernetes {
		result.Requirements[0].Availability = surveyUnknown
		result.Requirements[0].ReasonCode = surveyPolicyBlocked
	}
	return result
}

func (s *reportValidationSuite) observe(result *SurveyResult, candidates ...ExecutableCandidate) {
	item := &result.Requirements[0]
	item.Candidates = candidates
	lookup := LookupResult{Candidates: candidates}
	lookup.finish(len(candidates) > 0 &&
		(candidates[0].Origin == LookupExplicit || candidates[0].Origin == LookupExplicitEnv))
	item.Availability = surveyAvailability(lookup)
	item.ReasonCode = surveyObservationReason(lookup.ReasonCode, item.Availability)
	for i := range item.Candidates {
		if item.Candidates[i].ReasonCode == LookupInspectionDeferred {
			item.Candidates[i].ReasonCode = surveyPolicyBlocked
		}
	}
}
