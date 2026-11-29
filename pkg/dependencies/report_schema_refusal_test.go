package dependencies

import (
	"encoding/json"
	"os"
	"slices"
)

const reportKeyOSVersion = "osVersion"

var optionalReportKeys = []string{reportKeyOSVersion, "optionName", "detail", "isSymlink"}

func reportDocument(s *reportValidationSuite, report Report) map[string]any {
	s.T().Helper()
	raw, err := json.Marshal(report)
	s.Require().NoError(err)
	var document map[string]any
	s.Require().NoError(json.Unmarshal(raw, &document))
	return document
}

func nested(document map[string]any, path ...string) map[string]any {
	current := document
	for _, key := range path {
		switch value := current[key].(type) {
		case map[string]any:
			current = value
		case []any:
			current = value[0].(map[string]any)
		}
	}
	return current
}

func (s *reportValidationSuite) refusalReport() Report {
	result := s.result(toolDocker)
	s.observe(&result, ExecutableCandidate{
		Origin: LookupExplicit, LexicalPath: reportTestPath, State: FileMissing,
	})
	return s.format(result, reportMetadata())
}

func (s *reportValidationSuite) TestTheSchemaRefusesAReportMissingAnyField() {
	schema := s.compileReportSchema()
	report := s.refusalReport()
	s.requireSchemaValid(schema, report)
	for _, scope := range [][]string{
		nil, {"target"}, {"host"}, {"items"}, {"items", "candidates"},
	} {
		for key := range nested(reportDocument(s, report), scope...) {
			if slices.Contains(optionalReportKeys, key) {
				continue
			}
			document := reportDocument(s, report)
			delete(nested(document, scope...), key)
			raw, err := json.Marshal(document)
			s.Require().NoError(err)

			s.Error(s.schemaError(schema, raw), "%v %s", scope, key)
		}
	}
}

func (s *reportValidationSuite) TestTheSchemaRefusesUnknownFieldsAndValues() {
	schema := s.compileReportSchema()
	report := s.refusalReport()
	s.requireSchemaValid(schema, report)
	for name, mutate := range map[string]func(map[string]any){
		"top field":       func(d map[string]any) { d["extra"] = 1 },
		"target field":    func(d map[string]any) { nested(d, "target")["extra"] = 1 },
		"host field":      func(d map[string]any) { nested(d, "host")["extra"] = 1 },
		"item field":      func(d map[string]any) { nested(d, "items")["extra"] = 1 },
		"candidate field": func(d map[string]any) { nested(d, "items", "candidates")["extra"] = 1 },
		"availability":    func(d map[string]any) { d["availability"] = "ready" },
		"reason":          func(d map[string]any) { d["reasonCode"] = "dependency_unknown" },
		"policy":          func(d map[string]any) { d["policy"] = "managed" },
		"version":         func(d map[string]any) { d["schemaVersion"] = 2 },
		"system":          func(d map[string]any) { nested(d, "host")["goos"] = reportTestFreeBSD },
		"source kind":     func(d map[string]any) { nested(d, "target")["providerSourceKind"] = reportTestOther },
		"candidate kind":  func(d map[string]any) { nested(d, "items", "candidates")["sourceKind"] = reportTestOther },
		"no items":        func(d map[string]any) { d["items"] = []any{} },
		"empty message":   func(d map[string]any) { d["message"] = "" },
	} {
		s.Run(name, func() {
			document := reportDocument(s, report)
			mutate(document)
			raw, err := json.Marshal(document)
			s.Require().NoError(err)

			s.Error(s.schemaError(schema, raw))
		})
	}
}

func (s *reportValidationSuite) TestTheSchemaRefusesAnObservationWithoutAnIdentity() {
	schema := s.compileReportSchema()
	raw, err := os.ReadFile("testdata/contracts/report_incomplete_pair.json")
	s.Require().NoError(err)
	var document map[string]any
	s.Require().NoError(json.Unmarshal(raw, &document))
	s.Require().NoError(s.schemaError(schema, raw))

	delete(nested(document, "items", "candidates", "observation"), "fileIdentity")
	changed, err := json.Marshal(document)
	s.Require().NoError(err)

	s.Error(s.schemaError(schema, changed))
}
