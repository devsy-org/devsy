package dependencies

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const reportFullFixture = "testdata/contracts/report_all_fields.json"

// Properties the schema leaves optional, by the path of the object that holds
// them. Every other property is required. A digit in a path is written *.
var optionalReportFields = map[string][]string{
	"":                     {"hint", reportKeyManagedRecipe},
	"target":               {reportKeyAdapterVersion, reportKeyStaleAgainstRevision},
	reportKeyHost:          {reportKeyOSVersion},
	reportKeyManagedRecipe: {"candidateVersion", "illustrativeBundleRoot"},
	"items/*":              {"selectedPair"},
	"items/*/candidates/*": {
		reportKeyOptionName,
		"isSymlink",
		"observation",
		reportKeyDetail,
	},
	"items/*/candidates/*/observation": {"platform", "observedVersion"},
	"actions/*":                        {"disabledReasonCode", "cliCommand"},
}

// Text properties with no minimum length.
var emptyTextFields = []string{
	reportKeyOSVersion,
	"hint",
	reportKeyAdapterVersion,
	reportKeyStaleAgainstRevision,
	"candidateVersion",
	reportKeyOptionName,
	"resolvedPath",
	"lexicalPath",
	reportKeyDetail,
	"cliCommand",
}

type reportField struct {
	pointer string
	kind    string
	key     string
	element bool
}

type reportWalk struct {
	fields  []reportField
	objects []string
}

func joinReportPointer(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "/" + key
}

func normalizeReportPointer(pointer string) string {
	parts := strings.Split(pointer, "/")
	for i, part := range parts {
		if _, err := strconv.Atoi(part); err == nil {
			parts[i] = "*"
		}
	}
	return strings.Join(parts, "/")
}

func (w *reportWalk) visit(node any, pointer string) {
	kind := normalizeReportPointer(pointer)
	switch value := node.(type) {
	case map[string]any:
		w.objects = append(w.objects, pointer)
		for key, child := range value {
			childPointer := joinReportPointer(pointer, key)
			w.fields = append(w.fields, reportField{childPointer, kind, key, false})
			w.visit(child, childPointer)
		}
	case []any:
		for i, child := range value {
			childPointer := joinReportPointer(pointer, strconv.Itoa(i))
			w.fields = append(w.fields, reportField{childPointer, kind, strconv.Itoa(i), true})
			w.visit(child, childPointer)
		}
	}
}

func reportParent(document any, pointer string) (any, string) {
	parts := strings.Split(pointer, "/")
	current := document
	for _, part := range parts[:len(parts)-1] {
		current = reportChild(current, part)
	}
	return current, parts[len(parts)-1]
}

func reportChild(node any, part string) any {
	if list, ok := node.([]any); ok {
		index, _ := strconv.Atoi(part)
		return list[index]
	}
	return node.(map[string]any)[part]
}

func reportAssign(document any, pointer string, value any) {
	parent, last := reportParent(document, pointer)
	if list, ok := parent.([]any); ok {
		index, _ := strconv.Atoi(last)
		list[index] = value
		return
	}
	parent.(map[string]any)[last] = value
}

func (s *reportValidationSuite) fullReport() map[string]any {
	s.T().Helper()
	raw, err := os.ReadFile(reportFullFixture)
	s.Require().NoError(err)
	var document map[string]any
	s.Require().NoError(json.Unmarshal(raw, &document))
	return document
}

func (s *reportValidationSuite) fullReportFields() []reportField {
	walk := &reportWalk{}
	walk.visit(s.fullReport(), "")
	return walk.fields
}

func (s *reportValidationSuite) accepts(schema *jsonschema.Schema, document any) bool {
	s.T().Helper()
	raw, err := json.Marshal(document)
	s.Require().NoError(err)
	return s.schemaError(schema, raw) == nil
}

func (s *reportValidationSuite) TestEveryPropertyIsRequiredOrOptionalAsReviewed() {
	schema := s.compileReportSchema()
	s.Require().True(s.accepts(schema, s.fullReport()))
	for _, field := range s.fullReportFields() {
		if field.element {
			continue
		}
		document := s.fullReport()
		parent, last := reportParent(document, field.pointer)
		delete(parent.(map[string]any), last)

		optional := slices.Contains(optionalReportFields[field.kind], field.key)

		s.Equal(optional, s.accepts(schema, document), field.pointer)
	}
}

func (s *reportValidationSuite) TestNoPropertyOrArrayMemberAcceptsNull() {
	schema := s.compileReportSchema()
	for _, field := range s.fullReportFields() {
		document := s.fullReport()
		reportAssign(document, field.pointer, nil)

		s.False(s.accepts(schema, document), field.pointer)
	}
}

func (s *reportValidationSuite) TestEveryObjectRefusesAnExtraProperty() {
	schema := s.compileReportSchema()
	walk := &reportWalk{}
	walk.visit(s.fullReport(), "")
	s.Require().Len(walk.objects, 9)
	for _, object := range walk.objects {
		document := s.fullReport()
		reportAssign(document, joinReportPointer(object, "extra"), true)

		s.False(s.accepts(schema, document), object)
	}
}

func (s *reportValidationSuite) TestOnlyReviewedTextPropertiesMayBeEmpty() {
	schema := s.compileReportSchema()
	for _, field := range s.fullReportFields() {
		parent, last := reportParent(s.fullReport(), field.pointer)
		if _, isText := reportChild(parent, last).(string); !isText {
			continue
		}
		document := s.fullReport()
		reportAssign(document, field.pointer, "")

		s.Equal(
			slices.Contains(emptyTextFields, field.key),
			s.accepts(schema, document),
			field.pointer,
		)
	}
}

var reportEnumSets = map[string][]string{
	reportKeySurveyMode:    {"passive", "active_probe"},
	reportKeyAvailability:  {"available", surveyMissing, "incomplete", "unknown"},
	reportKeyCompatibility: {reportValueCompatible, "incompatible", "unknown"},
	reportKeyReachability:  {"reachable", "unreachable", "not_checked", "not_applicable"},
	reportKeyPolicy: {
		"external_only", "managed_allowed", "managed_selected", "unmanaged_custom_source",
		"unsupported",
	},
	reportKeyReasonCode: {
		"dependency_ready", "dependency_missing", "dependency_incomplete",
		"dependency_path_invalid", "dependency_version_incompatible",
		"dependency_version_unknown", "dependency_platform_unsupported",
		"dependency_policy_blocked", "dependency_runtime_unreachable",
		"dependency_auth_required", "dependency_probe_timeout", "dependency_integrity_failed",
		"dependency_store_unwritable", "dependency_recipe_unqualified",
		"dependency_selection_stale", "dependency_in_use", "dependency_operation_interrupted",
		"dependency_configuration_conflict", "dependency_offline_asset_missing",
		"dependency_indirect_launcher", "dependency_inaccessible",
	},
	reportKeyProviderSourceKind: {
		"builtin_internal", "canonical_external_release", "custom_github", "custom_local",
		"custom_url",
	},
	reportKeyCandidateSourceKind: {
		"explicit_option", "explicit_env", "managed_store", "external_path", "well_known_path",
		"app_bundle", "indirect_launcher",
	},
	reportKeyActionKind: {"install", "repair", "select", "remove", "open_docs"},
	reportKeyCheckId: {
		"adapter_release", "bundle_relocation", "macos_signing", "linux_virtualization",
		"runtime_update", "concurrency_and_removal", "environment_boundary", "desktop_cli_skew",
		"distribution_review",
	},
	reportKeyGoos:   {reportValueLinux, "darwin", "windows"},
	reportKeyGoarch: {"amd64", "arm64"},
	reportKeyVirtualizationCapability: {
		"kvm_available",
		"kvm_unavailable",
		"hypervisor_framework",
		"not_required",
		"unsupported",
	},
	"qualificationState": {"not_run", "blocked", "qualified"},
}

// Where each set applies in the full report.
var reportEnumLocations = map[string]string{
	reportKeySurveyMode:                  reportKeySurveyMode,
	reportKeyAvailability:                reportKeyAvailability,
	reportKeyCompatibility:               reportKeyCompatibility,
	reportKeyReachability:                reportKeyReachability,
	reportKeyPolicy:                      reportKeyPolicy,
	reportKeyReasonCode:                  reportKeyReasonCode,
	"target/providerSourceKind":          reportKeyProviderSourceKind,
	"host/goos":                          reportKeyGoos,
	"host/goarch":                        reportKeyGoarch,
	"host/virtualizationCapability":      reportKeyVirtualizationCapability,
	"managedRecipe/qualificationState":   "qualificationState",
	"managedRecipe/blockingChecks/0":     reportKeyCheckId,
	"items/0/availability":               reportKeyAvailability,
	"items/0/" + "compatibility":         reportKeyCompatibility,
	"items/0/" + "reachability":          reportKeyReachability,
	"items/0/" + "policy":                reportKeyPolicy,
	"items/0/reasonCode":                 reportKeyReasonCode,
	"items/0/selectedPair/sourceKind":    reportKeyCandidateSourceKind,
	"items/0/candidates/0/sourceKind":    reportKeyCandidateSourceKind,
	"items/0/candidates/0/availability":  reportKeyAvailability,
	"items/0/candidates/0/compatibility": reportKeyCompatibility,
	"items/0/candidates/0/reasonCode":    reportKeyReasonCode,
	"actions/0/kind":                     reportKeyActionKind,
	"actions/0/disabledReasonCode":       reportKeyReasonCode,
}

func (s *reportValidationSuite) TestEveryEnumAcceptsItsValuesAndRefusesOthers() {
	schema := s.compileReportSchema()
	for location, set := range reportEnumLocations {
		for _, value := range reportEnumSets[set] {
			document := s.fullReport()
			reportAssign(document, location, value)

			s.True(s.accepts(schema, document), location+" "+value)
		}
		for _, value := range []any{"unlisted", "", 1, true} {
			document := s.fullReport()
			reportAssign(document, location, value)

			s.False(s.accepts(schema, document), location)
		}
	}
}

func (s *reportValidationSuite) TestConstantsAcceptOnlyTheirValue() {
	schema := s.compileReportSchema()
	for location, wrong := range map[string][]any{
		"schema":                      {"devsy.dependencies.report.v2", ""},
		"schemaVersion":               {0, 2, 1.5, "1"},
		"managedRecipe/archiveLayout": {"nested", ""},
	} {
		for _, value := range wrong {
			document := s.fullReport()
			reportAssign(document, location, value)

			s.False(s.accepts(schema, document), location)
		}
	}
}

func (s *reportValidationSuite) TestArraysKeepTheirReviewedMinimumSize() {
	schema := s.compileReportSchema()
	for location, allowed := range map[string]bool{
		reportKeyItems:                 false,
		"managedRecipe/blockingChecks": false,
		"managedRecipe/expectedFiles":  false,
		"items/0/candidates":           true,
		"actions":                      true,
	} {
		document := s.fullReport()
		reportAssign(document, location, []any{})

		s.Equal(allowed, s.accepts(schema, document), location)
	}
}

func (s *reportValidationSuite) TestTheSchemaEnumsAreExactlyTheReviewedSets() {
	raw, err := os.ReadFile(reportSchemaFile)
	s.Require().NoError(err)
	var document map[string]any
	s.Require().NoError(json.Unmarshal(raw, &document))
	defs := document["$defs"].(map[string]any)
	for name, set := range map[string]string{
		"availabilityState": reportKeyAvailability, "compatibilityState": reportKeyCompatibility,
		"reachabilityState": reportKeyReachability, "policyState": reportKeyPolicy, reportKeyReasonCode: reportKeyReasonCode,
		reportKeyProviderSourceKind: reportKeyProviderSourceKind, reportKeyCandidateSourceKind: reportKeyCandidateSourceKind,
		reportKeyActionKind: reportKeyActionKind, reportKeyCheckId: reportKeyCheckId,
	} {
		s.ElementsMatch(reportEnumSets[set], schemaEnum(defs[name].(map[string]any)), name)
	}
	s.ElementsMatch(
		reportEnumSets[reportKeySurveyMode],
		schemaEnum(schemaProperty(document, reportKeySurveyMode)),
	)
	host := defs["hostIdentity"].(map[string]any)
	for _, name := range []string{reportKeyGoos, reportKeyGoarch, reportKeyVirtualizationCapability} {
		s.ElementsMatch(reportEnumSets[name], schemaEnum(schemaProperty(host, name)), name)
	}
	recipe := defs["managedRecipeStatus"].(map[string]any)
	s.ElementsMatch(
		reportEnumSets["qualificationState"],
		schemaEnum(schemaProperty(recipe, "qualificationState")),
	)
}

func schemaProperty(object map[string]any, name string) map[string]any {
	return object["properties"].(map[string]any)[name].(map[string]any)
}

func (s *reportValidationSuite) TestOnlyAnObjectIsAReport() {
	schema := s.compileReportSchema()
	for _, document := range []any{nil, "report", 1, true, []any{}, []any{s.fullReport()}} {
		s.False(s.accepts(schema, document))
	}
}

func schemaEnum(node map[string]any) []string {
	values := []string{}
	for _, value := range node["enum"].([]any) {
		values = append(values, value.(string))
	}
	return values
}
