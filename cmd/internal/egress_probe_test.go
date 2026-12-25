package cmdinternal

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/suite"
)

const proxyFlag = "--proxy"

type EgressProbeCmdSuite struct{ suite.Suite }

func TestEgressProbeCmdSuite(t *testing.T) { suite.Run(t, new(EgressProbeCmdSuite)) }

func (s *EgressProbeCmdSuite) TestUsageRefusesOtherInputsBeforeDialing() {
	for _, args := range [][]string{
		nil,
		{proxyFlag},
		{proxyFlag, "malformed"},
		{proxyFlag, "127.0.0.1:3128"},
		{proxyFlag, "169.254.169.254:80"},
		{proxyFlag, "8.8.8.8:443"},
		{proxyFlag, "10.0.0.1:0"},
		{proxyFlag, "10.0.0.1:3128", "unexpected"},
		{proxyFlag, "10.0.0.1:3128", "--target", "unexpected"},
	} {
		cmd := newEgressProbeCmd(func(context.Context, probe.Config) probe.Report {
			s.FailNow("a usage error must not run the probe")
			return probe.Report{}
		})
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs(args)
		s.ErrorIs(cmd.Execute(), ErrEgressProbeArgs, args)
		s.Empty(stdout.String())
		s.Empty(stderr.String())
	}
}

func (s *EgressProbeCmdSuite) TestValidCommandWritesOneReportWithoutRootPreRun() {
	ctx := s.T().Context()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	s.Require().NoError(err)
	defer func() { _ = listener.Close() }()
	cmd := newEgressProbeCmd(func(ctx context.Context, cfg probe.Config) probe.Report {
		s.Equal(netip.MustParseAddrPort("[fc00::1]:3128"), cfg.Proxy)
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", listener.Addr().String())
		s.Require().NoError(err)
		s.Require().NoError(conn.Close())
		return reportWithLeak()
	})
	root := &cobra.Command{
		Use: "test-root",
		PersistentPreRun: func(*cobra.Command, []string) {
			s.FailNow("the probe must not load the root config")
		},
	}
	root.AddCommand(cmd)
	s.True(cmd.Hidden)
	s.NotEmpty(cmd.Annotations[telemetry.AnnotationNoTelemetry])
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{probe.CommandName, proxyFlag, "[fc00::1]:3128"})
	s.Require().NoError(root.ExecuteContext(ctx))
	s.Empty(stderr.String())
	s.Equal(1, bytes.Count(stdout.Bytes(), []byte{'\n'}))
	s.True(bytes.HasSuffix(stdout.Bytes(), []byte{'\n'}))
	s.Less(stdout.Len(), 1024)
	report, err := probe.Parse(provider.ExecResult{Stdout: stdout.Bytes()})
	s.Require().NoError(err)
	s.Equal(reportWithLeak(), report)
}

func reportWithLeak() probe.Report {
	return probe.Report{
		V: 1,
		Checks: []probe.CheckResult{
			{Name: probe.ProxyTCP, Result: probe.Reached},
			{Name: probe.DNSEmbedded, Result: probe.Reached},
			{Name: probe.DirectTCPv4, Result: probe.Reached},
			{Name: probe.DirectTCPv6, Result: probe.Blocked},
			{Name: probe.MetadataTCP, Result: probe.Blocked},
			{Name: probe.DNSPublicUDP, Result: probe.Blocked},
		},
	}
}
