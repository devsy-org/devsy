package dependencies

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	reportInvalid           = "invalid passive dependency report input"
	reportRecipeUnqualified = "dependency_recipe_unqualified"
	// A lookup lists each distinct path once, so a longer list is not a real survey.
	maxReportCandidates = 256
	// Bounds for the paths a report would carry: one path, and all paths together.
	maxReportPathLength = 4096
	maxReportPathBytes  = 256 << 10
)

// The wire contract names these values only. A survey carrying anything else is
// refused, so a caller-supplied string is never echoed into a report.
var (
	reportOperatingSystems = []string{"linux", "darwin", "windows"}
	reportArchitectures    = []string{"amd64", "arm64"}
	reportVirtualization   = []string{
		"kvm_available", "kvm_unavailable", "hypervisor_framework", "not_required", "unsupported",
	}
	// Every non-empty reason an item may carry. The frozen schema lists the same set.
	reportReasonCodes = []string{
		LookupMissing, LookupInaccessible, LookupInvalidPath, LookupIndirectLauncher,
		surveyPolicyBlocked, surveyVersionUnknown, surveyPlatformUnsupported,
		"dependency_incomplete", reportRecipeUnqualified,
	}
)

// ValidatePassiveSurvey checks that a survey result is the passive result of a
// reviewed built-in binding in this catalog, and that every value a report
// would carry is bounded and free of secrets. Catalog identity and
// ContractVerified are consistency checks, not proof of an arbitrary
// caller-authored result. Reobservation is required before use.
func (c *Catalog) ValidatePassiveSurvey(result SurveyResult, metadata PassiveReportMetadata) error {
	_, err := c.validatedPassiveBinding(result, metadata)
	return err
}

// The redactor is caller code, so a panic in it is an invalid input and not a
// crash of the command.
func (c *Catalog) validatedPassiveBinding(
	result SurveyResult,
	metadata PassiveReportMetadata,
) (binding Binding, err error) {
	defer func() {
		if recover() != nil {
			binding, err = Binding{}, errors.New(reportInvalid)
		}
	}()
	binding, err = c.passiveReportBinding(result)
	if err != nil {
		return Binding{}, err
	}
	if !validReportMetadata(result, metadata) ||
		!validReportSurvey(result, binding, metadata.Redact) {
		return Binding{}, errors.New(reportInvalid)
	}
	return binding, nil
}

func (c *Catalog) passiveReportBinding(result SurveyResult) (Binding, error) {
	if c == nil || c.hash == "" || !c.validReportCatalog(result) {
		return Binding{}, errors.New(reportInvalid)
	}
	for _, binding := range c.document.Bindings {
		if binding.ID == result.BindingID && binding.Source.Kind == SourceInternal {
			return binding, nil
		}
	}
	return Binding{}, errors.New(reportInvalid)
}

func (c *Catalog) validReportCatalog(result SurveyResult) bool {
	return c.document.validate() == nil && result.CatalogID == c.ID() &&
		result.CatalogHash == c.Hash()
}

func validReportMetadata(result SurveyResult, metadata PassiveReportMetadata) bool {
	if metadata.Redact == nil || metadata.EvaluatedAt.IsZero() {
		return false
	}
	for _, value := range []string{
		result.Target.ContextName, result.Target.ProviderName,
		result.Target.ConfigRevision, result.Target.ProviderConfigRevision,
	} {
		if !safeReportIdentity(value, metadata.Redact) {
			return false
		}
	}
	if metadata.OSVersion != "" && !safeReportIdentity(metadata.OSVersion, metadata.Redact) {
		return false
	}
	return validReportEvaluation(metadata) && validReportHost(result.Host, metadata)
}

func validReportEvaluation(metadata PassiveReportMetadata) bool {
	evaluatedAt := metadata.EvaluatedAt.UTC().Format(time.RFC3339Nano)
	_, err := time.Parse(time.RFC3339Nano, evaluatedAt)
	return err == nil && metadata.Redact(evaluatedAt) == evaluatedAt
}

func validReportHost(host SurveyHost, metadata PassiveReportMetadata) bool {
	return slices.Contains(reportOperatingSystems, host.GOOS) &&
		slices.Contains(reportArchitectures, host.GOARCH) &&
		(host.NativeArchitecture == "" || slices.Contains(reportArchitectures, host.NativeArchitecture)) &&
		slices.Contains(reportVirtualization, metadata.VirtualizationCapability) &&
		(host.VirtualizationCapability == "" ||
			host.VirtualizationCapability == metadata.VirtualizationCapability)
}

func safeReportIdentity(value string, redact func(string) string) bool {
	if strings.TrimSpace(value) == "" || strings.ContainsRune(value, '@') ||
		!safeReportText(value, maxReportPathLength) || redact(value) != value {
		return false
	}
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme == "" && parsed.User == nil &&
		!strings.Contains(value, "://")
}

func safeReportText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) &&
		strings.IndexFunc(value, func(character rune) bool {
			return reportControlRune(character) || unicode.Is(unicode.Cf, character)
		}) == -1
}

func reportControlRune(character rune) bool {
	return unicode.IsControl(character) || unicode.In(character, unicode.Zl, unicode.Zp)
}

func validReportSurvey(result SurveyResult, binding Binding, redact func(string) string) bool {
	if !validReportPassiveState(result) {
		return false
	}
	item := result.Requirements[0]
	return validReportPolicy(result, binding) &&
		sameReportRequirement(item.Requirement, binding.Requirements[0]) &&
		validReportRequirementState(item) && validReportObservation(item, redact)
}

func validReportPassiveState(result SurveyResult) bool {
	return result.ContractVerified && !result.Executed &&
		result.AdapterStatus == "not_applicable" &&
		result.ManagedCapabilities == (SurveyManagedCapabilities{}) &&
		len(result.Requirements) == 1
}

func validReportPolicy(result SurveyResult, binding Binding) bool {
	policyReason := reportRecipeUnqualified
	policy := surveyExternalOnly
	if !slices.Contains(binding.Platforms, result.Host.GOOS+"/"+result.Host.GOARCH) {
		policyReason, policy = surveyPlatformUnsupported, surveyUnsupported
	}
	item := result.Requirements[0]
	return result.PolicyReason == policyReason && item.PolicyReason == policyReason &&
		item.Policy == policy
}

func validReportRequirementState(item RequirementSurvey) bool {
	return !item.Executed && item.Compatibility == surveyUnknown &&
		item.Reachability == surveyNotChecked && slices.Contains(reportReasonCodes, item.ReasonCode)
}

func sameReportRequirement(actual, expected Requirement) bool {
	return slices.Equal(actual.RequiredFor, expected.RequiredFor) &&
		actual.ToolID == expected.ToolID && actual.Purpose == expected.Purpose &&
		actual.Scope == expected.Scope &&
		actual.ExecutableOption == expected.ExecutableOption &&
		actual.ConfigurationOption == expected.ConfigurationOption &&
		sameReportGuidance(actual, expected)
}

func sameReportGuidance(actual, expected Requirement) bool {
	return actual.ProbeID == expected.ProbeID && actual.GuidanceID == expected.GuidanceID &&
		actual.WhenImageBackend == expected.WhenImageBackend
}

func validReportObservation(item RequirementSurvey, redact func(string) string) bool {
	if item.ExecutableLookupDisabled {
		return item.Requirement.ConfigurationOption == "" && len(item.Candidates) == 0 &&
			item.Availability == surveyUnknown && item.ReasonCode == surveyPolicyBlocked
	}
	if item.Requirement.ConfigurationOption != "" {
		return len(item.Candidates) == 0 && item.Availability == surveyUnknown &&
			item.ReasonCode == surveyPolicyBlocked
	}
	if len(item.Candidates) == 0 {
		return validReportEmptyLookup(item)
	}
	lookup, valid := reportLookupEvidence(item.Candidates, redact)
	if !valid {
		return false
	}
	availability := surveyAvailability(lookup)
	return item.Availability == availability &&
		item.ReasonCode == surveyObservationReason(lookup.ReasonCode, availability)
}

func validReportEmptyLookup(item RequirementSurvey) bool {
	return (item.Availability == surveyUnknown && item.ReasonCode == LookupInvalidPath) ||
		(item.Availability == surveyMissing && item.ReasonCode == LookupMissing)
}

func reportLookupEvidence(
	candidates []ExecutableCandidate,
	redact func(string) string,
) (LookupResult, bool) {
	if len(candidates) > maxReportCandidates || !safeReportPaths(candidates, redact) {
		return LookupResult{}, false
	}
	lookup := LookupResult{Candidates: slices.Clone(candidates)}
	for i, candidate := range lookup.Candidates {
		if !validReportCandidate(candidate) ||
			!consistentReportOrigin(lookup.Candidates[0].Origin, candidate.Origin) {
			return LookupResult{}, false
		}
		if candidate.State == FileDeferred {
			lookup.Candidates[i].ReasonCode = LookupInspectionDeferred
		}
	}
	explicit := lookup.Candidates[0].Origin == LookupExplicit ||
		lookup.Candidates[0].Origin == LookupExplicitEnv
	lookup.finish(explicit)
	return lookup, true
}

// A path is untrusted text that a report would print, so it gets the identity
// limits except for '@', which real paths contain, such as node@20 under Homebrew.
// A cleaned path never holds "://", so that text is a URL and not a path.
func safeReportPaths(candidates []ExecutableCandidate, redact func(string) string) bool {
	total := 0
	for _, candidate := range candidates {
		for _, path := range []string{candidate.LexicalPath, candidate.ResolvedPath} {
			total += len(path)
			if total > maxReportPathBytes || !safeReportPath(path, redact) {
				return false
			}
		}
	}
	return true
}

// Bidi overrides, zero-width characters and blank fillers never reach a log or
// a report. The one format character a path may hold is the zero-width
// non-joiner between two letters of a non-Latin script, which Persian names
// need. Passing validation does not make a path printable: the display rules
// apply more checks, and a caller that prints a path must apply them.
func safeReportPath(path string, redact func(string) string) bool {
	return len(path) <= maxReportPathLength && utf8.ValidString(path) &&
		strings.IndexFunc(path, unprintableReportRune) == -1 && !misplacedJoiner(path) &&
		!strings.Contains(path, "://") && redact(path) == path
}

func consistentReportOrigin(first, origin LookupOrigin) bool {
	if first == LookupExplicit || first == LookupExplicitEnv {
		return origin == first
	}
	return origin == LookupPATH || origin == LookupReviewed
}

func validReportCandidate(candidate ExecutableCandidate) bool {
	if candidate.Executed || !slices.Contains([]LookupOrigin{
		LookupExplicit, LookupExplicitEnv, LookupPATH, LookupReviewed,
	}, candidate.Origin) {
		return false
	}
	return slices.Contains(reportCandidateReasons(candidate), candidate.ReasonCode)
}

// An indirect launcher must carry its reason: the reason is the only signal a
// consumer has that an available candidate is a shim and not the runtime. An
// unknown state allows no reason, so it is refused.
func reportCandidateReasons(candidate ExecutableCandidate) []string {
	switch candidate.State {
	case FileDeferred:
		return []string{surveyPolicyBlocked}
	case FileExecutable, FileNonregular, FileNonexecutable:
		if candidate.Launcher {
			return []string{LookupIndirectLauncher}
		}
		return []string{""}
	case FileInaccessible:
		return []string{LookupInaccessible, LookupInvalidPath}
	case FileMissing, FileBrokenLink:
		return []string{""}
	default:
		return nil
	}
}
