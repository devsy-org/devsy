package dependencies

import "time"

const (
	reportPodman           = "podman"
	reportIndirectLauncher = "indirect_launcher"
	reportMessage          = "Passive inspection does not establish executable identity, " +
		"version, compatibility, or readiness."
	reportIdentityDetail = "Serialized file identity is unavailable; executable metadata " +
		"does not establish usable availability."
)

// FormatPassiveReport converts a validated survey result into a report without
// effects. The result must pass ValidatePassiveSurvey; any other input is
// refused. Reobservation is required before the report is used.
func (c *Catalog) FormatPassiveReport(
	result SurveyResult,
	metadata PassiveReportMetadata,
) (Report, error) {
	binding, err := c.validatedPassiveBinding(result, metadata)
	if err != nil {
		return Report{}, err
	}
	item := formatReportItem(result.Requirements[0])
	message := reportMessage
	if result.Requirements[0].ExecutableLookupDisabled {
		message = "Executable lookup is disabled. This report describes the saved provider requirement only."
	}
	return Report{
		Schema:        "devsy.dependencies.report.v1",
		SchemaVersion: 1,
		SurveyMode:    "passive",
		Target: ReportTarget{
			ContextName:            result.Target.ContextName,
			ProviderName:           result.Target.ProviderName,
			ProviderType:           binding.Source.InternalID,
			ProviderSourceID:       "internal:" + binding.Source.InternalID,
			ProviderSourceKind:     "builtin_internal",
			TrustedBuiltinIdentity: true,
			ConfigRevision:         result.Target.ConfigRevision,
			ProviderConfigRevision: result.Target.ProviderConfigRevision,
			EvaluatedAt:            metadata.EvaluatedAt.UTC().Format(time.RFC3339Nano),
		},
		Host: ReportHost{
			GOOS: result.Host.GOOS, GOARCH: result.Host.GOARCH, OSVersion: metadata.OSVersion,
			VirtualizationCapability: metadata.VirtualizationCapability,
		},
		Availability:  item.Availability,
		Compatibility: surveyUnknown,
		Reachability:  surveyNotChecked,
		Policy:        item.Policy,
		ReasonCode:    item.ReasonCode,
		Message:       message,
		Items:         []ReportItem{item},
		Actions:       []ReportAction{},
	}, nil
}

func formatReportItem(item RequirementSurvey) ReportItem {
	output := ReportItem{
		ID:            item.Requirement.ToolID,
		DisplayName:   reportToolLabel(item.Requirement.ToolID),
		Required:      true,
		Availability:  item.Availability,
		Compatibility: surveyUnknown,
		Reachability:  surveyNotChecked,
		Policy:        item.Policy,
		ReasonCode:    item.ReasonCode,
		Candidates:    []ReportCandidate{},
	}
	suppressed := false
	for _, candidate := range item.Candidates {
		if !displaySafePath(candidate.LexicalPath) || !displaySafePath(candidate.ResolvedPath) {
			suppressed = true
			continue
		}
		output.Candidates = append(
			output.Candidates,
			formatReportCandidate(candidate, item.Requirement),
		)
	}
	return finishReportItem(output, item, suppressed)
}

// A report never states that a tool is available: file metadata does not
// establish identity. An indirect launcher always keeps its reason on its own
// candidate. The item shows it only when the shim is the first usable candidate;
// an earlier deferred candidate is what would run, so the item stays policy_blocked.
func finishReportItem(output ReportItem, item RequirementSurvey, suppressed bool) ReportItem {
	if suppressed || item.Availability == surveyAvailable {
		output.Availability, output.ReasonCode = surveyUnknown, surveyPolicyBlocked
	} else if item.Availability != surveyUnknown || len(item.Candidates) > 0 {
		output.ReasonCode = surveyUnavailableReason(item.Availability)
	}
	if !suppressed && item.ReasonCode == LookupIndirectLauncher {
		output.ReasonCode = LookupIndirectLauncher
	}
	if item.Policy == surveyUnsupported {
		output.ReasonCode = surveyPlatformUnsupported
	}
	return output
}

func formatReportCandidate(candidate ExecutableCandidate, requirement Requirement) ReportCandidate {
	availability := surveyFileAvailability(candidate.State)
	reason := surveyUnavailableReason(availability)
	detail := ""
	if candidate.State == FileExecutable {
		availability, reason = surveyUnknown, surveyPolicyBlocked
		detail = reportIdentityDetail
	}
	source := string(candidate.Origin)
	if candidate.Launcher {
		source, reason = reportIndirectLauncher, LookupIndirectLauncher
	}
	return ReportCandidate{
		Component:     requirement.ToolID,
		SourceKind:    source,
		OptionName:    reportCandidateOption(candidate.Origin, requirement.ExecutableOption),
		LexicalPath:   candidate.LexicalPath,
		ResolvedPath:  candidate.ResolvedPath,
		IsSymlink:     candidate.IsSymlink,
		Availability:  availability,
		Compatibility: surveyUnknown,
		ReasonCode:    reason,
		Detail:        detail,
	}
}

func reportCandidateOption(origin LookupOrigin, option string) string {
	if origin == LookupExplicit || origin == LookupExplicitEnv {
		return option
	}
	return ""
}

func reportToolLabel(tool string) string {
	switch tool {
	case toolDocker:
		return "Docker"
	case reportPodman:
		return "Podman"
	case "apple-container":
		return "Apple Container"
	default:
		return "Kubernetes configuration"
	}
}
