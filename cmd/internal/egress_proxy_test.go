//go:build !windows

package cmdinternal

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/egressproxy"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/suite"
)

const (
	egressConfigFlag = "--config"
	eventSocketName  = "events.sock"
)

type EgressProxyCmdSuite struct {
	suite.Suite
}

func TestEgressProxyCmdSuite(t *testing.T) {
	suite.Run(t, new(EgressProxyCmdSuite))
}

func (s *EgressProxyCmdSuite) TestTheCommandIsHiddenAndSkipsTheSharedPreRun() {
	cmd := NewEgressProxyCmd()
	s.True(cmd.Hidden)
	s.Equal("egress-proxy", cmd.Name())
	s.Require().NotNil(cmd.PersistentPreRunE)
	s.NoError(cmd.PersistentPreRunE(cmd, nil))
	found, _, err := NewInternalCmd(nil).Find([]string{"egress-proxy"})
	s.Require().NoError(err)
	s.Equal("egress-proxy", found.Name())
}

func (s *EgressProxyCmdSuite) TestTheCommandNeverSendsTelemetry() {
	cmd := NewEgressProxyCmd()
	s.Equal(config.BoolTrue, cmd.Annotations[telemetry.AnnotationNoTelemetry])
}

func (s *EgressProxyCmdSuite) TestTheConfigFlagIsRequiredAndArgsAreRefused() {
	cmd := NewEgressProxyCmd()
	cmd.SetArgs(nil)
	cmd.SetOut(&discard{})
	cmd.SetErr(&discard{})
	s.Error(cmd.Execute())

	cmd = NewEgressProxyCmd()
	cmd.SetArgs([]string{egressConfigFlag, "x.json", "extra"})
	cmd.SetOut(&discard{})
	cmd.SetErr(&discard{})
	s.Error(cmd.Execute())
}

func (s *EgressProxyCmdSuite) TestAWildcardBindFailsBeforeAnythingStarts() {
	path := s.writeConfig("0.0.0.0/0", 3128)
	s.Require().ErrorContains(egressproxy.RunFile(context.Background(), path), "bindNetwork")
	s.Error(
		egressproxy.RunFile(
			context.Background(),
			filepath.Join(filepath.Dir(path), "missing.json"),
		),
	)
}

func (s *EgressProxyCmdSuite) TestTheCommandFailsWithoutAMatchingInterface() {
	path := s.writeConfig("192.0.2.1/32", 3128)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := NewEgressProxyCmd()
	cmd.SetArgs([]string{egressConfigFlag, path})
	cmd.SetErr(&discard{})
	s.ErrorContains(cmd.ExecuteContext(ctx), "no usable interface address")
}

func (s *EgressProxyCmdSuite) TestTheSharedRootPreRunDoesNotRun() {
	var rootRan bool
	root := &cobra.Command{
		Use:               "devsy",
		PersistentPreRunE: func(*cobra.Command, []string) error { rootRan = true; return nil },
	}
	root.AddCommand(NewInternalCmd(&flags.GlobalFlags{}))
	root.SetArgs(
		[]string{
			"internal",
			"egress-proxy",
			egressConfigFlag,
			filepath.Join(s.T().TempDir(), "x.json"),
		},
	)
	root.SetOut(&discard{})
	root.SetErr(&discard{})
	s.Error(root.Execute())
	s.False(rootRan, "the root pre-run loads config the sidecar does not have")
}

func (s *EgressProxyCmdSuite) TestSIGTERMStopsTheProxyAndReturnsNil() {
	network := s.proxyTestNetwork()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	s.Require().NoError(err)
	port := ln.Addr().(*net.TCPAddr).Port
	s.Require().NoError(ln.Close())
	path := s.writeConfig(network.String(), port)
	socket := &net.UnixAddr{Name: filepath.Join(filepath.Dir(path), eventSocketName), Net: "unix"}
	events, err := net.ListenUnix("unix", socket)
	s.Require().NoError(err)
	defer func() { _ = events.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- egressproxy.RunFile(ctx, path) }()
	s.waitForProxy(events)
	s.Require().NoError(syscall.Kill(os.Getpid(), syscall.SIGTERM))
	select {
	case err := <-done:
		s.NoError(err)
	case <-time.After(5 * time.Second):
		s.FailNow("proxy did not stop on SIGTERM")
	}
}

func (s *EgressProxyCmdSuite) writeConfig(network string, port int) string {
	dir, err := os.MkdirTemp("", "esc")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = os.RemoveAll(dir) })
	raw, err := json.Marshal(sidecar.Config{
		Version:      sidecar.ConfigVersion,
		SessionID:    "p-test-pool-abcdefghij",
		BindNetwork:  network,
		BindPort:     port,
		EventsSocket: filepath.Join(dir, eventSocketName),
		Egress:       poolconfig.Egress{Default: poolconfig.EgressDeny},
		AlwaysDeny:   []string{"10.0.0.0/8"},
	})
	s.Require().NoError(err)
	path := filepath.Join(dir, "egress.json")
	s.Require().NoError(os.WriteFile(path, raw, 0o600))
	return path
}

func (s *EgressProxyCmdSuite) proxyTestNetwork() netip.Prefix {
	addrs, err := net.InterfaceAddrs()
	s.Require().NoError(err)
	networks := make(map[netip.Prefix]int)
	for _, addr := range addrs {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsGlobalUnicast() {
			continue
		}
		ip := prefix.Addr()
		network := netip.PrefixFrom(ip, 24).Masked()
		networks[network]++
	}
	for network, count := range networks {
		if count == 1 {
			return network
		}
	}
	s.T().Skip("host has no non-loopback global-unicast IPv4 address alone in a /24")
	return netip.Prefix{}
}

func (s *EgressProxyCmdSuite) waitForProxy(events *net.UnixListener) {
	deadline := time.Now().Add(5 * time.Second)
	s.Require().NoError(events.SetDeadline(deadline))
	conn, err := events.AcceptUnix()
	s.Require().NoError(err, "proxy did not connect after binding")
	defer func() { _ = conn.Close() }()
	s.Require().NoError(conn.SetReadDeadline(deadline))
	reader := bufio.NewReader(conn)
	preface, err := reader.ReadString('\n')
	s.Require().NoError(err)
	s.Equal(`{"t":"ready","proto":2}`+"\n", preface)
	raw, err := reader.ReadBytes('\n')
	s.Require().NoError(err)
	event, err := channel.Decode(raw)
	s.Require().NoError(err)
	s.Require().Equal(channel.KindReady, event.Kind)
}

type discard struct{}

func (*discard) Write(p []byte) (int, error) { return len(p), nil }
