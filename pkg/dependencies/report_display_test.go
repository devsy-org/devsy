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

func joinReportPathParts(parts ...string) string {
	return strings.Join(parts, "")
}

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

// Each path is omitted whole; none is repaired or partly shown.
var misleadingPaths = map[string]string{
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
	"entity colon":     "/tmp/[x](javascript&#58;alert(1))/docker",
	"named entity":     "/tmp/[x](javascript&colon;alert(1))/docker",
	"markdown host":    "/tmp/[x](//evil.example/x)/docker",
	"html tag":         "/tmp/<img src=//evil/x onerror=alert(1)>/docker",
	"double quote":     `/tools/"quoted"/docker`,
	"backtick":         "/tools/`tick`/docker",
	"percent":          "/tools/javascript%3Aalert(1)/docker",
	"ampersand":        "/tools/a&b/docker",
	"leading slashes":  "//host/share/docker",
	"unc":              `\\host\share\docker.exe`,
	"device":           walkPipeDocker,
	"www":              "/tools/WWW.example.com/docker",
	"fullwidth colon":  "/tools/https\uff1a//evil/docker",
	"division slash":   "/tools/a\u2215b/docker",
	"modifier colon":   "/tools/https\ua789x/docker",
	"ratio":            "/tools/a\u2236b/docker",
	"small colon":      "/tools/a\ufe55b/docker",
	"fullwidth at":     "/tools/a\uff20b/docker",
	"fullwidth slash":  "/tools/a\uff0fb/docker",
	"mark then letter": "/tools/pe\u0301\u0430/docker",
	"fullwidth token":  joinReportPathParts("/tools/", "\uff47\uff48\uff50", "_x/docker"),
	"fullwidth www":    "/tools/ｗｗｗ.example.com/docker",
	"fullwidth key":    "/tools/ｔｏｋｅｎ=abc/docker",
	"email":            "/home/user@example.com/docker",
	"short domain":     "/tools/a@b.io/docker",
	"www after space":  "/a/x www.evil.com",
	"www in parens":    "/a/(www.evil.com",
	"token after _":    joinReportPathParts("/tools/_", "ghp_", "x/docker"),
	"token after (":    joinReportPathParts("/tools/(", "ghp_", "x/docker"),
	"token after -":    joinReportPathParts("/tools/foo-", "ghp_", "x/docker"),
	"token after dot":  joinReportPathParts("/tools/x.", "ghp_", "x/docker"),
	"token after gap":  joinReportPathParts("/tools/x ", "ghp_", "x/docker"),
	"email suffix":     "/tools/a@b.com-old/docker",
	"email in words":   "/tools/John a@b.com x/docker",
	"nested email":     "/tools/a.b@c.example.org/docker",
	"windows email":    `C:\tools\user@example.com\docker.exe`,
	"file scheme":      "file:/etc/passwd",
	"scheme after gap": "/tools/ JavaScript:x",
	"upper case":       "DATA:text/html,x",
	"mail scheme":      "/tools/mailto:ops/docker",
	"user info":        joinReportPathParts("user:", "pw", "@host/x"),
	"windows user":     joinReportPathParts(`C:\tools\user:`, "pw", `@host\docker.exe`),
	"token":            joinReportPathParts("/tools/", "token=", "abc123/bin"),
	"mixed case key":   joinReportPathParts("/tools/", "API_Password=", "hunter2/docker"),
}

func (s *reportValidationSuite) TestPathsThatCouldMisleadAreOmittedNotRepaired() {
	for name, path := range misleadingPaths {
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
		"/Users/me/My Tools/docker", "/Users/O'Brien/bin/docker",
		"/opt/homebrew/opt/python@3.12/bin/docker", "/tools/skate/docker", "/tools/xoxz-x/docker",
		"/nix/store/7h6icyvqv6lqd5ysbyz3pmfwk6ijjjj3-docker-28.0.1/bin/docker", "/tools/eyJx.y/docker",
		"/tools/xoxb_x/docker", "/tools/task-x/docker", "/tools/py3sk-x/docker", "/tools/disk-sk/docker",
		"/opt/homebrew/opt/python@3.12-beta/bin/docker", "/tools/@scope.dev/docker",
		"/tools/a@.com/docker", "/tools/a@b.c/docker",
		`C:\tools\docker.exe`,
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

func (s *reportValidationSuite) TestAnEncodedReportKeepsABackslashPathExactly() {
	path := `C:\tools\docker.exe`
	report := s.formatPaths(path, path, productionReportMetadata())
	s.Require().Len(report.Items[0].Candidates, 1)

	encoded, err := json.Marshal(report)
	s.Require().NoError(err)

	s.Contains(string(encoded), `C:\\tools\\docker.exe`)
	var decoded Report
	s.Require().NoError(json.Unmarshal(encoded, &decoded))
	s.Equal(path, decoded.Items[0].Candidates[0].LexicalPath)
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

func (s *reportValidationSuite) TestEachMarkupCharacterAloneIsOmitted() {
	for _, character := range []string{"&", "<", ">", "[", "]", "`", "\"", "%", "\u2013", "\u00d7", "\u00b4"} {
		path := "/tools/a" + character + "b/docker"

		report := s.formatPaths(path, "", productionReportMetadata())

		s.Empty(report.Items[0].Candidates, path)
	}
}

func (s *reportValidationSuite) TestVendorCredentialPrefixesAreOmitted() {
	for _, prefix := range []string{
		"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "sk-", "sk_live_",
		"AIza", "xoxa-", "xoxb-", "xoxp-", "xoxr-", "xoxs-", "eyJa.b.",
	} {
		for _, path := range []string{
			"/tools/" + prefix + "x/docker", "/tools/key=" + prefix + "x/docker",
			`C:\tools\` + prefix + `\docker.exe`,
		} {
			report := s.formatPaths(path, "", productionReportMetadata())

			s.Empty(report.Items[0].Candidates, path)
		}
	}
}

func (s *reportValidationSuite) TestTokensWithOrdinaryPrefixesNeedTheirRealShape() {
	hf := "hf_" + strings.Repeat("a1", 17)
	npm := "npm_" + strings.Repeat("Z9", 18)
	for _, name := range []string{hf, hf + "x", npm, npm + "x", "xapp-" + "1-A0123-4567-abcdef", "xapp-9-x", "xapp-12-x"} {
		for _, path := range []string{"/tools/" + name + "/docker", "/tools/key=" + name + "/docker"} {
			report := s.formatPaths(path, "", productionReportMetadata())

			s.Empty(report.Items[0].Candidates, path)
		}
	}
	for _, name := range []string{
		"hf_transfer", "npm_config_cache", "xapp-defaults", "xapp-1", "xapp-1x-", "xapp-", "xapp-a-b-c",
		hf[:len(hf)-1], npm[:len(npm)-1], "hf_" + strings.Repeat("a", 33) + "-" + "a",
		"npm_" + strings.Repeat("a", 35) + "_a",
	} {
		path := "/tools/" + name + "/docker"

		report := s.formatPaths(path, path, productionReportMetadata())

		s.Require().Len(report.Items[0].Candidates, 1, path)
	}
}

func (s *reportValidationSuite) TestAWSPrefixListIsPinned() {
	s.Equal(
		[]string{"AKIA", "ASIA", "AIDA", "AROA", "ABIA", "ACCA", "ANPA", "ANVA", "AGPA", "APKA"},
		awsIDPrefixes,
	)
}

func (s *reportValidationSuite) TestNoncharactersAreOmittedAndTheirNeighboursAreNot() {
	for _, character := range []rune{
		0xfdd0, 0xfdef, 0xfffe, 0xffff, 0x1fffe, 0x1ffff, 0x2fffe, 0x10fffe, 0x10ffff,
	} {
		path := "/tools/do" + string(character) + "cker/docker"

		s.False(displaySafePath(path), "%U", character)
		s.True(noncharacter(character), "%U", character)
	}
	for _, character := range []rune{0xfdcf, 0xfdf0, 0xfffd, 0x10000, 0x1fffd, 0x20000, 0x10fffd} {
		s.False(noncharacter(character), "%U", character)
	}
}

func (s *reportValidationSuite) TestAWSKeyIDsAreOmittedButAsiaDirectoriesStay() {
	const tail = "ABCDEFGH12345678"
	for _, prefix := range awsIDPrefixes {
		for _, path := range []string{
			"/tools/" + prefix + tail + "/docker", "/tools/key=" + prefix + tail + "x/docker",
			`C:\tools\` + prefix + tail + `\docker.exe`,
		} {
			report := s.formatPaths(path, "", productionReportMetadata())

			s.Empty(report.Items[0].Candidates, path)
		}
		for _, name := range []string{
			prefix, prefix + "N", prefix + "PAC", prefix + tail[:15], prefix + "abcdefgh12345678",
			prefix + "_" + tail,
		} {
			path := "/tools/" + name + "/docker"

			report := s.formatPaths(path, path, productionReportMetadata())

			s.Require().Len(report.Items[0].Candidates, 1, path)
		}
	}
}

// Validation refuses these first; the display rules are the second layer.
func (s *reportValidationSuite) TestDisplayRulesOmitUnprintableCharacters() {
	for _, character := range []string{
		"\u202a", "\u202b", "\u202c", "\u202d", "\u202e", "\u2066", "\u2067", "\u2068", "\u2069",
		"\u200b", "\u200d", "\ufeff", "\u00ad", "\u200e", "\u2060", "\u3164", "\uffa0", "\u115f",
		"\u1160", "\u2800", "\ufffc", "\u2028", "\u2029", "\n", "\u0085", "\u2065", "\ufff0", "\ufff8",
		"\U000e0000", "\U000e0041", "\U000e0fff",
	} {
		path := "/tools/do" + character + "cker/docker"

		s.False(displaySafePath(path), "%U", []rune(character)[0])
	}
}

func (s *reportValidationSuite) TestAJoinerKeepsPersianNamesAndNothingElse() {
	persian := "/Users/\u0645\u06cc\u200c\u062e\u0648\u0627\u0647/docker"

	report := s.formatPaths(persian, persian, productionReportMetadata())

	s.Require().Len(report.Items[0].Candidates, 1)
	s.Equal(persian, report.Items[0].Candidates[0].LexicalPath)
	for _, path := range []string{
		"/usr/bin/doc\u200cker", "/tools/gh\u200cp_x/docker", "/tools/pass\u200cword=x/docker",
		"/tools/AKIA\u200cABCDEFGH12345678/docker", "/tools/\u200c\u0645/docker",
		"/tools/\u0645\u200c/docker", "/tools/\u0645\u200cd/docker", "/tools/d\u200c\u0645/docker",
		"/tools/\u0645\u200c\u200c\u0645/docker", "/tools/1\u200c2/docker",
		"\u200c/tools/docker", "/tools/docker\u200c", "/tools/\u0645\u200c",
		"/tools/\U0001d41a\u200c\U0001d428/docker", "/tools/\u0645\u200c\u0300/docker",
	} {
		s.False(displaySafePath(path), path)
	}
}

func (s *reportValidationSuite) TestSymbolsThatFoldToASeparatorAreOmitted() {
	for _, character := range []string{"\u2100", "\u2101", "\u2105", "\u2106"} {
		path := "/tools/" + character + "/docker"

		report := s.formatPaths(path, "", productionReportMetadata())

		s.Empty(report.Items[0].Candidates, "%U", []rune(character)[0])
	}
}
