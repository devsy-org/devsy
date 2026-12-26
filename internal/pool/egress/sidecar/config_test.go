package sidecar

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/stretchr/testify/suite"
)

const (
	testSession = "p-test-pool-abcdefghij"
	keyDefault  = "default"
	keyAllow    = "allow"
	testPoolNet = "172.30.0.0/16"
	valDeny     = "deny"
	keyPorts    = "ports"
	keyHost     = "host"
	hostA       = "a.example.com"
	keyBindNet  = "bindNetwork"
	keyBindPort = "bindPort"
	testPort    = 3128
	noBindMatch = "no usable interface address"
)

type ConfigSuite struct {
	suite.Suite
}

func TestConfigSuite(t *testing.T) {
	suite.Run(t, new(ConfigSuite))
}

func absPath(parts ...string) string {
	return string(filepath.Separator) + filepath.Join(parts...)
}

func (s *ConfigSuite) TestAValidConfigParses() {
	cfg, err := s.parse(s.valid())
	s.Require().NoError(err)
	s.Equal(testSession, cfg.SessionID)
	s.Equal(testPoolNet, cfg.BindNetwork)
	s.Equal(testPort, cfg.BindPort)
	s.Len(cfg.Egress.Allow, 1)
	s.Equal([]string{testPoolNet}, cfg.AlwaysDeny)
}

func (s *ConfigSuite) TestInvalidBindNetworksAreRefused() {
	for _, network := range []string{
		"", "0.0.0.0/0", "::/0", "fd00::/64", "172.0.0.0/7", "172.30.0.2",
		"169.254.77.0/24", "169.254.0.0/16", "169.0.0.0/8", "fe80::/10",
	} {
		doc := s.valid()
		doc[keyBindNet] = network
		_, err := s.parse(doc)
		s.ErrorContains(err, keyBindNet, "bind network %q", network)
	}
}

func (s *ConfigSuite) TestTheSmallestAllowedBindNetworkIsAnIPv4Slash8() {
	for _, network := range []string{"10.0.0.0/8", "172.30.0.2/32"} {
		doc := s.valid()
		doc[keyBindNet] = network
		_, err := s.parse(doc)
		s.NoError(err, "bind network %q", network)
	}
}

func (s *ConfigSuite) TestSelectBindIPReadsEveryInterfaceAddressType() {
	prefix := netip.MustParsePrefix(testPoolNet)
	mapped := net.ParseIP("::ffff:172.30.0.2")
	for name, addr := range map[string]net.Addr{
		"ipnet":  &net.IPNet{IP: net.IPv4(172, 30, 0, 2), Mask: net.CIDRMask(16, 32)},
		"ipaddr": &net.IPAddr{IP: net.IPv4(172, 30, 0, 2)},
		"mapped": &net.IPAddr{IP: mapped},
	} {
		ip, err := selectBindIP(prefix, []net.Addr{addr})
		s.Require().NoError(err, name)
		s.Equal("172.30.0.2", ip.String(), name)
	}
}

func (s *ConfigSuite) TestSelectBindIPSkipsAddressTypesItCannotRead() {
	prefix := netip.MustParsePrefix(testPoolNet)
	for name, addr := range map[string]net.Addr{
		"unix": &net.UnixAddr{Name: "/run/x.sock", Net: "unix"},
		"nil":  nil,
		"none": &net.IPAddr{},
	} {
		_, err := selectBindIP(prefix, []net.Addr{addr})
		s.ErrorContains(err, noBindMatch, name)
	}
}

func (s *ConfigSuite) TestInvalidBindPortsAreRefused() {
	for _, port := range []int{-1, 0, 65536} {
		doc := s.valid()
		doc[keyBindPort] = port
		_, err := s.parse(doc)
		s.ErrorContains(err, keyBindPort, "bind port %d", port)
	}
}

func (s *ConfigSuite) TestResolveBindPicksTheSingleMatch() {
	cfg := Config{BindNetwork: "172.30.0.99/16", BindPort: testPort}
	bind, err := resolveBind(cfg, fakeInterfaceAddrs("127.0.0.1", "::1", "10.1.0.2", "172.30.0.2"))
	s.Require().NoError(err)
	s.Equal("172.30.0.2:3128", bind)
}

func (s *ConfigSuite) TestResolveBindRefusesNoMatches() {
	cfg := Config{BindNetwork: testPoolNet, BindPort: testPort}
	bind, err := resolveBind(cfg, fakeInterfaceAddrs("10.1.0.2"))
	s.ErrorContains(err, noBindMatch)
	s.Empty(bind)
}

func (s *ConfigSuite) TestResolveBindRefusesNoUsableMatch() {
	for _, ip := range []string{"0.0.0.0", "127.0.0.1", "224.0.0.1"} {
		cfg := Config{BindNetwork: ip + "/32", BindPort: testPort}
		bind, err := resolveBind(cfg, fakeInterfaceAddrs(ip))
		s.ErrorContains(err, noBindMatch)
		s.Empty(bind)
	}
}

func (s *ConfigSuite) TestSelectBindIPRefusesLinkLocalAddresses() {
	for network, ip := range map[string]string{
		"169.254.77.0/24": "169.254.77.2",
		"169.0.0.0/8":     "169.254.1.1",
		"fe80::/10":       "fe80::1",
	} {
		addrs, err := fakeInterfaceAddrs(ip)()
		s.Require().NoError(err)
		got, err := selectBindIP(netip.MustParsePrefix(network), addrs)
		s.ErrorContains(err, noBindMatch, "address %s", ip)
		s.False(got.IsValid())
	}
}

func (s *ConfigSuite) TestResolveBindRefusesTwoMatches() {
	for network, ips := range map[string][]string{
		testPoolNet: {"172.30.0.2", "172.30.0.3"},
		"0.0.0.0/8": {"0.1.0.1", "0.0.0.0"},
	} {
		cfg := Config{BindNetwork: network, BindPort: testPort}
		bind, err := resolveBind(cfg, fakeInterfaceAddrs(ips...))
		s.Require().ErrorContains(err, "more than one interface address")
		s.NotContains(err.Error(), ips[0])
		s.Empty(bind)
	}
}

func (s *ConfigSuite) TestResolveBindRefusesEnumerationFailure() {
	cfg := Config{BindNetwork: testPoolNet, BindPort: testPort}
	bind, err := resolveBind(cfg, func() ([]net.Addr, error) {
		return nil, errors.New("interface detail")
	})
	s.Require().ErrorContains(err, "cannot list interface addresses")
	s.NotContains(err.Error(), "interface detail")
	s.Empty(bind)
}

func (s *ConfigSuite) TestBadValuesAreRefused() {
	cases := map[string]func(map[string]any){
		"version":        func(d map[string]any) { d["version"] = 2 },
		"no version":     func(d map[string]any) { delete(d, "version") },
		"session":        func(d map[string]any) { d["sessionId"] = "Bad Session" },
		"relative sock":  func(d map[string]any) { d["eventsSocket"] = "events/s.sock" },
		"no sock":        func(d map[string]any) { delete(d, "eventsSocket") },
		"default allow":  func(d map[string]any) { d["egress"] = map[string]any{keyDefault: "allow"} },
		"bad rule":       func(d map[string]any) { d["egress"] = map[string]any{keyAllow: []any{map[string]any{}}} },
		"bad deny":       func(d map[string]any) { d["alwaysDeny"] = []string{"172.30.0.0"} },
		"mapped deny":    func(d map[string]any) { d["alwaysDeny"] = []string{"::ffff:10.0.0.0/104"} },
		"negative":       func(d map[string]any) { d["maxConns"] = -1 },
		"huge conns":     func(d map[string]any) { d["maxConns"] = 1 << 30 },
		"negative idle":  func(d map[string]any) { d["idleSeconds"] = -1 },
		"huge idle":      func(d map[string]any) { d["idleSeconds"] = maxSeconds + 1 },
		"huge lifetime":  func(d map[string]any) { d["lifetimeSeconds"] = maxSeconds + 1 },
		"no deny list":   func(d map[string]any) { delete(d, "alwaysDeny") },
		"empty deny":     func(d map[string]any) { d["alwaysDeny"] = []string{} },
		"unknown field":  func(d map[string]any) { d["extra"] = true },
		"legacy bind":    func(d map[string]any) { d["bind"] = "172.30.0.2:3128" },
		"unknown nested": func(d map[string]any) { d["egress"] = map[string]any{keyDefault: valDeny, "x": 1} },
	}
	for name, mutate := range cases {
		doc := s.valid()
		mutate(doc)
		_, err := s.parse(doc)
		s.Error(err, name)
	}
}

func (s *ConfigSuite) TestEgressRulesFollowThePoolConfigRules() {
	rule := func(key string, value any) map[string]any {
		return map[string]any{key: value, keyPorts: []int{443}}
	}
	cases := map[string][]any{
		"noncanonical cidr": {rule("cidr", "20.1.2.3/16")},
		"reserved cidr":     {rule("cidr", "169.254.169.254/32")},
		"loopback cidr":     {rule("cidr", "127.0.0.0/8")},
		"too wide cidr":     {rule("cidr", "20.0.0.0/4")},
		"duplicate rule": {
			rule(keyHost, hostA), rule(keyHost, hostA),
		},
		"duplicate cidr spelling": {
			rule("cidr", "20.0.0.0/16"), rule("cidr", "20.0.0.0/16"),
		},
		"duplicate port": {
			map[string]any{keyHost: hostA, keyPorts: []int{443, 443}},
		},
		"port range":    {map[string]any{keyHost: hostA, keyPorts: []int{70000}}},
		"host and cidr": {map[string]any{keyHost: hostA, "cidr": "20.0.0.0/16"}},
		"internal host": {rule(keyHost, "db.internal")},
		"uppercase":     {rule(keyHost, "A.example.com")},
		"ip as host":    {rule(keyHost, "20.1.1.1")},
		"mapped cidr":   {rule("cidr", "::ffff:20.0.0.0/104")},
		"v6 metadata":   {rule("cidr", "fd00:ec2::254/128")},
	}
	for name, allow := range cases {
		doc := s.valid()
		doc["egress"] = map[string]any{keyDefault: valDeny, keyAllow: allow}
		_, err := s.parse(doc)
		s.Error(err, name)
	}
}

func (s *ConfigSuite) TestARuleWithNoPortsIsAccepted() {
	doc := s.valid()
	doc["egress"] = map[string]any{
		keyDefault: valDeny,
		keyAllow:   []any{map[string]any{keyHost: hostA}},
	}
	cfg, err := s.parse(doc)
	s.Require().NoError(err)
	policy, err := cfg.policy()
	s.Require().NoError(err)
	s.True(policy.CheckName(hostA, 443).Allow)
	s.False(policy.CheckName(hostA, 8443).Allow)
}

func (s *ConfigSuite) TestAMissingDefaultIsRefused() {
	doc := s.valid()
	doc["egress"] = map[string]any{}
	_, err := s.parse(doc)
	s.ErrorContains(err, valDeny)
}

func (s *ConfigSuite) TestProxyLimitsReachTheProxyConfig() {
	const bind = "192.0.2.1:3128"
	cfg := Config{
		SessionID: testSession,
		MaxConns:  7, IdleSeconds: 11, LifetimeSeconds: 13,
	}
	got := proxyConfig(cfg, bind)
	s.Equal(7, got.MaxConns)
	s.Equal(11*time.Second, got.IdleTimeout)
	s.Equal(13*time.Second, got.MaxLifetime)
	s.Equal(testSession, got.SessionID)
	s.Equal(bind, got.Bind)

	zero := proxyConfig(Config{}, bind)
	s.Zero(zero.MaxConns)
	s.Zero(zero.IdleTimeout)
	s.Zero(zero.MaxLifetime)
}

func (s *ConfigSuite) TestAlwaysDenyReachesThePolicy() {
	doc := s.valid()
	doc["egress"] = map[string]any{
		keyDefault: valDeny,
		keyAllow:   []any{map[string]any{"cidr": "10.0.0.0/8", keyPorts: []int{443}}},
	}
	doc["alwaysDeny"] = []string{"10.1.0.0/16"}
	cfg, err := s.parse(doc)
	s.Require().NoError(err)
	policy, err := cfg.policy()
	s.Require().NoError(err)

	s.Equal(egress.PoolNetwork, policy.CheckAddr(netip.MustParseAddr("10.1.2.3"), 443).Reason)
	s.True(policy.CheckAddr(netip.MustParseAddr("10.9.9.9"), 443).Allow)
}

func (s *ConfigSuite) TestTheRefusalNamesTheCause() {
	doc := s.valid()
	delete(doc, "alwaysDeny")
	_, err := s.parse(doc)
	s.ErrorContains(err, "alwaysDeny")
}

func (s *ConfigSuite) TestTrailingDataAndBadJSONAreRefused() {
	raw, err := json.Marshal(s.valid())
	s.Require().NoError(err)
	for name, data := range map[string][]byte{
		"two objects": append(append([]byte{}, raw...), raw...),
		"trailing":    append(append([]byte{}, raw...), []byte(" x")...),
		"truncated":   raw[:len(raw)/2],
		"empty":       nil,
		"array":       []byte("[]"),
	} {
		_, err := Parse(data)
		s.Error(err, name)
	}
}

func (s *ConfigSuite) TestAnOversizedConfigIsRefusedWithoutBeingParsed() {
	doc := s.valid()
	doc["sessionId"] = strings.Repeat("a", maxConfigBytes)
	raw, err := json.Marshal(doc)
	s.Require().NoError(err)
	_, err = Parse(raw)
	s.ErrorContains(err, "larger than")
}

func (s *ConfigSuite) TestLoadReadsAFileAndRefusesAMissingOrOversizedOne() {
	dir := s.T().TempDir()
	raw, err := json.Marshal(s.valid())
	s.Require().NoError(err)
	path := filepath.Join(dir, "egress.json")
	s.Require().NoError(os.WriteFile(path, raw, 0o600))
	cfg, err := Load(path)
	s.Require().NoError(err)
	s.Equal(testSession, cfg.SessionID)

	_, err = Load(filepath.Join(dir, "missing.json"))
	s.Error(err)

	big := filepath.Join(dir, "big.json")
	s.Require().NoError(os.WriteFile(big, []byte(strings.Repeat(" ", maxConfigBytes+1)), 0o600))
	_, err = Load(big)
	s.ErrorContains(err, "larger than")
}

func (s *ConfigSuite) valid() map[string]any {
	return map[string]any{
		"version":      1,
		"sessionId":    testSession,
		keyBindNet:     testPoolNet,
		keyBindPort:    testPort,
		"eventsSocket": absPath("events", "s.sock"),
		"egress": map[string]any{
			keyDefault: valDeny,
			keyAllow:   []any{map[string]any{keyHost: "*.example.com", keyPorts: []int{443}}},
		},
		"alwaysDeny": []string{testPoolNet},
	}
}

func (s *ConfigSuite) parse(doc map[string]any) (Config, error) {
	raw, err := json.Marshal(doc)
	s.Require().NoError(err)
	return Parse(raw)
}

func fakeInterfaceAddrs(ips ...string) func() ([]net.Addr, error) {
	addrs := make([]net.Addr, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, &net.IPAddr{IP: net.ParseIP(ip)})
	}
	return func() ([]net.Addr, error) { return addrs, nil }
}
