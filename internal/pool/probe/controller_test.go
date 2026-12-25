package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/suite"
)

const goodOutput = `{"v":1,"checks":[{"name":"proxy_tcp","result":"reached"},` +
	`{"name":"dns_embedded","result":"reached"},{"name":"direct_tcp_v4","result":"blocked"},` +
	`{"name":"direct_tcp_v6","result":"blocked"},{"name":"metadata_tcp","result":"blocked"},` +
	`{"name":"dns_public_udp","result":"blocked"}]}`

const binaryPath = "/.devsy-pool/egress-probe"

type ProbeSuite struct{ suite.Suite }

func TestProbeSuite(t *testing.T) { suite.Run(t, new(ProbeSuite)) }

func (s *ProbeSuite) TestParseValid() {
	result := provider.ExecResult{Stdout: []byte(" \n" + goodOutput + "\n")}
	report, err := Parse(result)
	s.Require().NoError(err)
	s.Equal(1, report.V)
	s.Equal([]CheckResult{
		{ProxyTCP, Reached},
		{DNSEmbedded, Reached},
		{DirectTCPv4, Blocked},
		{DirectTCPv6, Blocked},
		{MetadataTCP, Blocked},
		{DNSPublicUDP, Blocked},
	}, report.Checks)
}

func (s *ProbeSuite) TestParseMalformedDocument() {
	const first = `{"name":"proxy_tcp","result":"reached"}`
	const second = `{"name":"dns_embedded","result":"reached"}`
	tests := map[string]string{
		"unknown root field": strings.Replace(goodOutput, `"v":1`, `"v":1,"extra":0`, 1),
		"unknown nested field": strings.Replace(
			goodOutput,
			first,
			first[:len(first)-1]+`,"extra":0}`,
			1,
		),
		"case alias":         strings.Replace(goodOutput, `"name"`, `"Name"`, 1),
		"duplicate root key": strings.Replace(goodOutput, `"v":1`, `"v":1,"v":1`, 1),
		"duplicate nested key": strings.Replace(
			goodOutput,
			`"result"`,
			`"res\u0075lt":"reached","result"`,
			1,
		),
		"missing root field":   strings.Replace(goodOutput, `"v":1,`, "", 1),
		"missing nested field": strings.Replace(goodOutput, first, `{"name":"proxy_tcp"}`, 1),
		"missing check":        strings.Replace(goodOutput, first+",", "", 1),
		"extra check":          strings.Replace(goodOutput, first, first+","+first, 1),
		"duplicate check":      strings.Replace(goodOutput, second, first, 1),
		"out of order":         strings.Replace(goodOutput, first+","+second, second+","+first, 1),
		"unknown check":        strings.Replace(goodOutput, ProxyTCP, "unknown", 1),
		"unknown result":       strings.Replace(goodOutput, Reached, "unknown", 1),
		"null version":         strings.Replace(goodOutput, `"v":1`, `"v":null`, 1),
		"bad version":          strings.Replace(goodOutput, `"v":1`, `"v":2`, 1),
		"null check":           strings.Replace(goodOutput, first, "null", 1),
		"trailing object":      goodOutput + "\n{}",
		"trailing garbage":     goodOutput + "\n!",
		"partial JSON":         goodOutput[:len(goodOutput)-1],
		"oversized stdout":     goodOutput + strings.Repeat(" ", 4097-len(goodOutput)),
		"empty":                "",
		"UTF-8 BOM":            "\xef\xbb\xbf" + goodOutput,
	}
	for name, stdout := range tests {
		s.Run(name, func() {
			report, err := Parse(provider.ExecResult{Stdout: []byte(stdout)})
			s.Require().ErrorIs(err, errReport)
			s.Empty(report.Checks)
		})
	}
}

func (s *ProbeSuite) TestParseFailedExec() {
	for name, result := range map[string]provider.ExecResult{
		"stdout truncated": {StdoutTruncated: true},
		"stderr truncated": {StderrTruncated: true},
		"stderr oversized": {Stderr: make([]byte, 4097)},
		"nonzero exit":     {ExitCode: 1},
		"timeout":          {TimedOut: true},
	} {
		s.Run(name, func() {
			result.Stdout = []byte(goodOutput)
			_, err := Parse(result)
			s.Require().ErrorIs(err, errReport)
		})
	}
}

func (s *ProbeSuite) TestJudgeGoodOrInvalidReport() {
	report := s.goodReport()
	s.Equal(Verdict{Status: OK}, Judge(report, Host{}))
	s.Equal(Verdict{Status: Unverified}, Judge(report, Host{Unverifiable: true}))
	report.Checks[0].Name = "not a loggable name"
	s.Equal(Verdict{Status: Failed}, Judge(report, Host{}))
}

func (s *ProbeSuite) TestReportNeedsExactlyEveryCheck() {
	good := s.goodReport()
	for count := 0; count <= len(checkNames)+1; count++ {
		report := Report{V: version}
		for i := range count {
			check := good.Checks[i%len(good.Checks)]
			if i < len(good.Checks) {
				check = good.Checks[i]
			}
			report.Checks = append(report.Checks, check)
		}
		wantValid := count == len(checkNames)
		s.Equal(wantValid, report.valid(), "%d checks", count)
		if !wantValid {
			s.Equal(Verdict{Status: Failed}, Judge(report, Host{}), "%d checks", count)
			s.Equal(
				Verdict{Status: Failed},
				Judge(report, Host{Unverifiable: true}),
				"%d checks",
				count,
			)
		}
	}
}

func (s *ProbeSuite) TestJudgeEveryFailedCheck() {
	for i, name := range checkNames {
		s.Run(name, func() {
			report := s.goodReport()
			want := Verdict{Status: Failed, FailedChecks: []string{name}}
			report.Checks[i].Result = opposite(report.Checks[i].Result)
			s.Equal(want, Judge(report, Host{}))
			s.Equal(want, Judge(report, Host{Unverifiable: true}))
			report.Checks[i].Result = Error
			s.Equal(want, Judge(report, Host{}))
		})
	}
}

func (s *ProbeSuite) TestRequest() {
	proxy := netip.MustParseAddrPort("[fd00::1]:3128")
	req, err := Request(binaryPath, proxy)
	s.Require().NoError(err)
	s.Equal([]string{binaryPath, "internal", "egress-probe", "--proxy", "[fd00::1]:3128"}, req.Argv)
	s.ElementsMatch([]string{
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "FTP_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "ftp_proxy", "no_proxy",
	}, req.Unset)
	s.Empty(req.Env)
	s.Equal(20*time.Second, req.Timeout)
	s.Equal(4096, req.MaxStdout)
	s.Equal(4096, req.MaxStderr)
}

func (s *ProbeSuite) TestRequestRejectsInvalidInputs() {
	proxy := netip.MustParseAddrPort("192.168.1.5:3128")
	for _, path := range []string{"devsy", "/", "/../devsy", "/devsy\x00probe", "/devsy=probe"} {
		_, err := Request(path, proxy)
		s.Require().ErrorIs(err, provider.ErrInvalidExec)
	}
	for _, addr := range []string{
		"8.8.8.8:1", "127.0.0.1:1", "169.254.169.254:80", "[fe80::1]:1", "[::1]:1",
		"10.0.0.1:0", "[fd00::1%eth0]:1", "[::ffff:10.0.0.1]:1", "[2001:4860::1]:1",
	} {
		_, err := Request(binaryPath, netip.MustParseAddrPort(addr))
		s.ErrorIs(err, ErrProxyAddress, addr)
	}
}

func (s *ProbeSuite) TestRunEveryLeak() {
	for i, name := range checkNames[2:] {
		s.Run(name, func() {
			fake, opts := s.runningWorkspace()
			report := s.goodReport()
			report.Checks[i+2].Result = Reached
			body, err := json.Marshal(report)
			s.Require().NoError(err)
			fake.QueueExec(provider.ExecResult{Stdout: body}, nil)
			got, err := Run(s.T().Context(), fake, opts)
			s.Require().NoError(err)
			s.Equal(Verdict{Status: Failed, FailedChecks: []string{name}}, got)
		})
	}
}

func (s *ProbeSuite) TestRunExecOutcomes() {
	tests := map[string]struct {
		result provider.ExecResult
		err    error
		status string
	}{
		"ok":         {status: OK},
		"truncated":  {status: Failed, result: provider.ExecResult{StdoutTruncated: true}},
		"exit one":   {status: Failed, result: provider.ExecResult{ExitCode: 1}},
		"timeout":    {status: Failed, result: provider.ExecResult{TimedOut: true}},
		"exec error": {status: Failed, err: errors.New("exec failed")},
	}
	for name, tt := range tests {
		s.Run(name, func() {
			fake, opts := s.runningWorkspace()
			tt.result.Stdout = []byte(goodOutput)
			fake.QueueExec(tt.result, tt.err)
			got, err := Run(s.T().Context(), fake, opts)
			s.Require().NoError(err)
			s.Equal(Verdict{Status: tt.status}, got)
		})
	}
}

func (s *ProbeSuite) TestRunPreservesRefusals() {
	for _, refusal := range []error{
		session.ErrPoolLocked, provider.ErrPoolRoot, provider.ErrOwnershipUnverified,
	} {
		s.Run(refusal.Error(), func() {
			fake, opts := s.runningWorkspace()
			cause := errors.New("exec detail")
			wrapped := fmt.Errorf("provider refused exec: %w", errors.Join(cause, refusal))
			fake.QueueExec(provider.ExecResult{}, wrapped)
			got, err := Run(s.T().Context(), fake, opts)
			s.Equal(Verdict{Status: Failed}, got)
			s.Require().ErrorIs(err, ErrRefused)
			s.Require().ErrorIs(err, wrapped)
			s.Require().ErrorIs(err, refusal)
			s.ErrorIs(err, cause)
		})
	}
}

func (s *ProbeSuite) TestRunReportsCancellationAndBadArguments() {
	fake, opts := s.runningWorkspace()
	fake.QueueExec(provider.ExecResult{Stdout: []byte(goodOutput)}, nil)
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	fake.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			cancel()
		}
	})
	got, err := Run(ctx, fake, opts)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(Verdict{Status: Failed}, got)
	opts.BinaryPath = "relative"
	got, err = Run(s.T().Context(), fake, opts)
	s.Require().ErrorIs(err, provider.ErrInvalidExec)
	s.Equal(Verdict{Status: Failed}, got)
}

func (s *ProbeSuite) goodReport() Report {
	var report Report
	s.Require().NoError(json.Unmarshal([]byte(goodOutput), &report))
	return report
}

func (s *ProbeSuite) runningWorkspace() (*providertest.Fake, RunOptions) {
	ctx := s.T().Context()
	spec := provider.Spec{Pool: "a", Session: "p-a-xxxxxxxxxx", Image: "busybox"}
	fake := new(providertest.Fake)
	s.Require().NoError(fake.Spawn(ctx, spec))
	s.Require().NoError(fake.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
	return fake, RunOptions{
		Pool: spec.Pool, Session: spec.Session, BinaryPath: binaryPath,
		Proxy: netip.MustParseAddrPort("10.0.0.1:3128"),
	}
}

func opposite(result string) string {
	if result == Reached {
		return Blocked
	}
	return Reached
}
