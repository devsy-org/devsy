package docker

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/suite"
)

type NetplanSuite struct {
	suite.Suite
}

func TestNetplanSuite(t *testing.T) {
	suite.Run(t, new(NetplanSuite))
}

const (
	twoSubnets = `{"Subnet":"10.0.0.0/24","Gateway":"10.0.0.1"},` +
		`{"Subnet":"10.0.1.0/24","Gateway":"10.0.1.1"}`
	inspectOK = `{"Id":"x","Name":"devsy-pool-a-out","Driver":"bridge","Internal":false,` +
		`"EnableIPv6":false,"Labels":{"devsy.sh/pool-shared":"a"},"Scope":"local",` +
		`"Options":{"com.docker.network.bridge.enable_icc":"false"},` +
		`"IPAM":{"Config":[{"Subnet":"172.20.0.0/16","Gateway":"172.20.0.1"}]}}`
	sessionNetOK = `{"Id":"y","Driver":"bridge","Internal":true,` +
		`"IPAM":{"Config":[{"Subnet":"172.21.0.0/16","Gateway":"172.21.0.1"}]}}`
)

func (s *NetplanSuite) TestAGoodBridgePassesTheCheck() {
	n := s.parse(inspectOK)
	s.NoError(n.checkBridge("a"))
	sub, err := n.subnet()
	s.Require().NoError(err)
	s.Equal(netip.MustParsePrefix("172.20.0.0/16"), sub.prefix)
	s.Equal(netip.MustParseAddr("172.20.0.1"), sub.gateway)
}

const (
	wantICC    = "between containers"
	wantShared = "shared label"
	wantOption = "unexpected option"
	wantPlain  = "not a plain local bridge"
	flagTrue   = "true"
)

type bridgeCase struct {
	mutate func(*netInfo)
	want   string
}

func bridgeCases() map[string]bridgeCase {
	return map[string]bridgeCase{
		"driver":          {func(n *netInfo) { n.Driver = "macvlan" }, "driver"},
		"internal":        {func(n *netInfo) { n.Internal = true }, "internal"},
		"icc true":        {func(n *netInfo) { n.Options[optICC] = flagTrue }, wantICC},
		"icc missing":     {func(n *netInfo) { delete(n.Options, optICC) }, wantICC},
		"icc uppercase":   {func(n *netInfo) { n.Options[optICC] = "False" }, wantICC},
		"no masquerade":   {func(n *netInfo) { n.Options[optMasq] = "false" }, wantOption},
		"masquerade 0":    {func(n *netInfo) { n.Options[optMasq] = "0" }, wantOption},
		"masquerade caps": {func(n *netInfo) { n.Options[optMasq] = "False" }, wantOption},
		"routed gateway": {
			func(n *netInfo) { n.Options["com.docker.network.bridge.gateway_mode_ipv4"] = "routed" },
			wantOption,
		},
		"host bridge name": {
			func(n *netInfo) { n.Options["com.docker.network.bridge.name"] = "docker0" },
			wantOption,
		},
		"host binding": {
			func(n *netInfo) { n.Options["com.docker.network.bridge.host_binding_ipv4"] = "0.0.0.0" },
			wantOption,
		},
		"mtu": {
			func(n *netInfo) { n.Options["com.docker.network.driver.mtu"] = "1500" },
			wantOption,
		},
		"swarm scope": {func(n *netInfo) { n.Scope = "swarm" }, wantPlain},
		"no scope":    {func(n *netInfo) { n.Scope = "" }, wantPlain},
		"attachable":  {func(n *netInfo) { n.Attach = true }, wantPlain},
		"ingress":     {func(n *netInfo) { n.Ingress = true }, wantPlain},
		"config only": {func(n *netInfo) { n.CfgOnly = true }, wantPlain},
		"config from": {func(n *netInfo) { n.CfgFrom.Network = "template" }, wantPlain},
		"wrong name":  {func(n *netInfo) { n.Name = "devsy-pool-a-other" }, "name"},
		"no shared label": {
			func(n *netInfo) { n.Labels = nil }, wantShared,
		},
		"other pool's label": {
			func(n *netInfo) { n.Labels[provider.LabelShared] = "b" }, wantShared,
		},
		"empty label value": {
			func(n *netInfo) { n.Labels[provider.LabelShared] = "" }, wantShared,
		},
		"unrelated label only": {
			func(n *netInfo) { n.Labels = map[string]string{"owner": "someone"} }, wantShared,
		},
		"session pool label": {
			func(n *netInfo) { n.Labels[provider.LabelPool] = "a" }, "session pool label",
		},
		"ipv6":      {func(n *netInfo) { n.IPv6 = true }, "IPv6"},
		"no subnet": {func(n *netInfo) { n.IPAM.Config = nil }, "0 subnets"},
		"two subnets": {func(n *netInfo) {
			n.IPAM.Config = append(n.IPAM.Config, ipamConfig{"10.9.0.0/24", "10.9.0.1"})
		}, "2 subnets"},
		"gateway outside": {func(n *netInfo) { n.IPAM.Config[0].Gateway = "10.9.0.1" }, "gateway"},
	}
}

// Each case starts from a bridge that passes and breaks one field, so a case
// can only fail on the check it names.
func (s *NetplanSuite) TestABridgeThatDiffersInOneCheckedSettingIsRefused() {
	s.Require().NoError(s.parse(inspectOK).checkBridge("a"), "the base bridge must pass")
	for name, tc := range bridgeCases() {
		n := s.parse(inspectOK)
		tc.mutate(&n)
		err := n.checkBridge("a")
		s.Require().Error(err, name)
		s.Contains(err.Error(), tc.want, name)
	}
}

func (s *NetplanSuite) TestAnEmptyPoolNeverMatchesAnUnlabelledNetwork() {
	n := s.parse(inspectOK)
	n.Name = "devsy-pool--out"
	n.Labels = nil
	err := n.checkBridge("")
	s.Require().Error(err)
	s.Contains(err.Error(), "empty")
}

func (s *NetplanSuite) TestABridgeOfAnotherPoolIsRefused() {
	err := s.parse(inspectOK).checkBridge("b")
	s.Require().Error(err)
	s.Contains(err.Error(), "name")
}

func (s *NetplanSuite) TestMasqueradeMayBeExplicitlyOn() {
	n := s.parse(inspectOK)
	n.Options[optMasq] = flagTrue
	s.NoError(n.checkBridge("a"))
}

func (s *NetplanSuite) TestInternalNetworkIdentityAndSettings() {
	const pool, id = "a", "p-a-abcdefghij"
	good := func() netInfo {
		n := s.parse(sessionNetOK)
		n.Name, n.Scope = resourcePrefix+id, scopeLocal
		n.Labels = labelsFor(pool, id)
		return n
	}
	s.Require().NoError(good().checkInternal(pool, id, false))
	for name, mutate := range internalMutations() {
		s.Run(name, func() {
			n := good()
			mutate(&n)
			s.Error(n.checkInternal(pool, id, false))
		})
	}
	s.Run("foreign session", func() {
		n := good()
		const foreignID = "p-b-abcdefghij"
		n.Name, n.Labels[provider.LabelSession] = resourcePrefix+foreignID, foreignID
		s.Error(n.checkInternal(pool, foreignID, false))
	})
}

func internalMutations() map[string]func(*netInfo) {
	return map[string]func(*netInfo){
		"session name":          func(n *netInfo) { n.Name += "-other" },
		"pool label":            func(n *netInfo) { n.Labels[provider.LabelPool] = "b" },
		"missing pool label":    func(n *netInfo) { delete(n.Labels, provider.LabelPool) },
		"session label":         func(n *netInfo) { n.Labels[provider.LabelSession] = "p-a-xxxxxxxxxx" },
		"missing session label": func(n *netInfo) { delete(n.Labels, provider.LabelSession) },
		"non-bridge driver":     func(n *netInfo) { n.Driver = "macvlan" },
		"scope":                 func(n *netInfo) { n.Scope = "swarm" },
		"attachable":            func(n *netInfo) { n.Attach = true },
		"ingress":               func(n *netInfo) { n.Ingress = true },
		"config only":           func(n *netInfo) { n.CfgOnly = true },
		"config from":           func(n *netInfo) { n.CfgFrom.Network = "other" },
		"non-internal":          func(n *netInfo) { n.Internal = false },
		"options":               func(n *netInfo) { n.Options = map[string]string{optICC: "true"} },
		"ipv6 enabled":          func(n *netInfo) { n.IPv6 = true },
		"no subnets":            func(n *netInfo) { n.IPAM.Config = nil },
		"extra subnet":          func(n *netInfo) { n.IPAM.Config = append(n.IPAM.Config, n.IPAM.Config[0]) },
		"invalid subnet":        func(n *netInfo) { n.IPAM.Config[0].Subnet = "bad" },
		"wrong gateway":         func(n *netInfo) { n.IPAM.Config[0].Gateway = "1.2.3.4" },
	}
}

func (s *NetplanSuite) TestIsolatedInternalNetworkOptionsAndIPAM() {
	const pool, id = "a", "p-a-abcdefghij"
	n := s.parse(sessionNetOK)
	n.Name, n.Scope, n.Labels = resourcePrefix+id, scopeLocal, labelsFor(pool, id)
	s.ErrorContains(n.checkInternal(pool, id, true), "only isolated IPv4 gateway mode")
	n.Options = map[string]string{optGateway: isolated, optICC: "false"}
	s.ErrorContains(n.checkInternal(pool, id, true), "only isolated IPv4 gateway mode")
	n.Options = map[string]string{optGateway: "routed"}
	s.ErrorContains(n.checkInternal(pool, id, true), "only isolated IPv4 gateway mode")
	n.Options[optGateway] = isolated
	s.NoError(n.checkInternal(pool, id, true))
	s.Error(n.checkInternal(pool, id, false))
	n.IPv6 = true
	s.ErrorContains(n.checkInternal(pool, id, true), "IPv6 enabled")
	n.IPv6 = false
	n.IPAM.Config[0].Gateway = "1.2.3.4"
	s.ErrorContains(n.checkInternal(pool, id, true), "gateway is not inside")
	n.IPAM.Config[0].Gateway = ""
	s.Require().NoError(n.checkInternal(pool, id, true))
	sub, err := n.ipv4Subnet(true)
	s.Require().NoError(err)
	s.False(sub.gateway.IsValid())
	s.Require().Contains(alwaysDeny([]subnet{sub}, testBridgeSubnet()), sub.prefix.String())
	s.NotContains(alwaysDeny([]subnet{sub}, testBridgeSubnet()), "invalid Prefix")
}

func testBridgeSubnet() subnet {
	return subnet{netip.MustParsePrefix("172.31.0.0/16"), netip.MustParseAddr("172.31.0.1")}
}

func (s *NetplanSuite) TestSubnetRefusesWhatTheAddressPlanCannotUse() {
	cases := map[string]string{
		"none":         `{"IPAM":{"Config":[]}}`,
		"two":          `{"IPAM":{"Config":[` + twoSubnets + `]}}`,
		"ipv6 flag":    `{"EnableIPv6":true,"IPAM":{"Config":[{"Subnet":"10.0.0.0/24","Gateway":"10.0.0.1"}]}}`,
		"ipv6 subnet":  `{"IPAM":{"Config":[{"Subnet":"fd00::/64","Gateway":"fd00::1"}]}}`,
		"noncanonical": `{"IPAM":{"Config":[{"Subnet":"10.0.0.5/24","Gateway":"10.0.0.1"}]}}`,
		"no gateway":   `{"IPAM":{"Config":[{"Subnet":"10.0.0.0/24"}]}}`,
		"gateway out":  `{"IPAM":{"Config":[{"Subnet":"10.0.0.0/24","Gateway":"10.0.1.1"}]}}`,
		"bad subnet":   `{"IPAM":{"Config":[{"Subnet":"nope","Gateway":"10.0.0.1"}]}}`,
	}
	for name, doc := range cases {
		_, err := s.parse(doc).subnet()
		s.Error(err, name)
	}
}

func (s *NetplanSuite) TestParseNetworkRefusesBadJSON() {
	_, err := parseNetwork([]byte("{"))
	s.Error(err)
}

func (s *NetplanSuite) TestParseSidecarAddress() {
	sub := subnet{netip.MustParsePrefix("172.21.0.0/16"), netip.MustParseAddr("172.21.0.1")}
	const good = `"internal":{"NetworkID":"session-id","IPAddress":"172.21.0.9"}`
	const bridge = `"outbound":{"NetworkID":"bridge-id","IPAddress":"172.28.0.2"}`
	container := func(networks string) string {
		return `{"NetworkSettings":{"Networks":{` + networks + `}}}`
	}
	inspect := func(networks string) string { return "[" + container(networks) + "]" }

	got, err := parseSidecarAddress([]byte(inspect(good+","+bridge)), "session-id", sub)
	s.Require().NoError(err)
	s.Equal(netip.MustParseAddr("172.21.0.9"), got)

	for name, raw := range map[string]string{
		"bad JSON":         "[{",
		"bad endpoint":     inspect(good + `,"outbound":[]`),
		"no container":     "[]",
		"two containers":   "[" + container(good) + "," + container(bridge) + "]",
		"no session":       inspect(bridge),
		"no IP":            inspect(`"internal":{"NetworkID":"session-id"}`),
		"no network ID":    inspect(`"internal":{"IPAddress":"172.21.0.9"}`),
		"extra endpoint":   inspect(good + `,"duplicate":{"NetworkID":"session-id","IPAddress":"172.21.0.10"}`),
		"extra IP":         inspect(`"internal":{"NetworkID":"session-id","IPAddress":"172.21.0.9,172.21.0.10"}`),
		"IPv6":             inspect(`"internal":{"NetworkID":"session-id","IPAddress":"fd00::9"}`),
		"IPv4-mapped IPv6": inspect(`"internal":{"NetworkID":"session-id","IPAddress":"::ffff:172.21.0.9"}`),
		"outside subnet":   inspect(`"internal":{"NetworkID":"session-id","IPAddress":"172.28.0.2"}`),
		"gateway":          inspect(`"internal":{"NetworkID":"session-id","IPAddress":"172.21.0.1"}`),
	} {
		s.Run(name, func() {
			got, err := parseSidecarAddress([]byte(raw), "session-id", sub)
			s.Error(err)
			s.False(got.IsValid())
		})
	}

	_, err = parseSidecarAddress([]byte(inspect(`"internal":{"IPAddress":"172.21.0.9"}`)), "", sub)
	s.Error(err, "an empty network ID cannot identify a session")
}

func (s *NetplanSuite) TestTheBindAddressUsesTheProxyPort() {
	s.Equal("172.21.0.2:3128", bindAddress(netip.MustParseAddr("172.21.0.2")))
}

func (s *NetplanSuite) TestAlwaysDenyHoldsEverySessionSubnetTheBridgeAndTheGateways() {
	bridge := subnet{netip.MustParsePrefix("172.20.0.0/16"), netip.MustParseAddr("172.20.0.1")}
	nets := []subnet{
		{netip.MustParsePrefix("172.21.0.0/16"), netip.MustParseAddr("172.21.0.1")},
		{netip.MustParsePrefix("172.22.0.0/16"), netip.MustParseAddr("172.22.0.1")},
		{netip.MustParsePrefix("172.21.0.0/16"), netip.MustParseAddr("172.21.0.1")},
	}
	s.Equal([]string{
		"172.20.0.0/16", "172.20.0.1/32",
		"172.21.0.0/16", "172.21.0.1/32",
		"172.22.0.0/16", "172.22.0.1/32",
	}, alwaysDeny(nets, bridge))
	s.Equal([]string{"172.20.0.0/16", "172.20.0.1/32"}, alwaysDeny(nil, bridge))
}

func (s *NetplanSuite) TestACapacityFailureMapsToTheAddressSpaceError() {
	for _, text := range []string{
		"Error response from daemon: all predefined address pools have been fully subnetted",
		"Error response from daemon: could not find an available, non-overlapping IPv4 address " +
			"pool among the defined address pools: [{172.17.0.0 16}]",
	} {
		err := mapCreateError(
			&CommandError{Command: kindNetwork + " " + verbCreate, Stderr: text, Err: errInjected},
		)
		s.ErrorIs(err, ErrNoAddressSpace, text)
		s.ErrorIs(err, errInjected, "the cause stays in the chain")
	}
}

func (s *NetplanSuite) TestAnExplicitSubnetOverlapIsNotACapacityError() {
	overlap := &CommandError{
		Command: kindNetwork + " " + verbCreate,
		Stderr:  "Error response from daemon: Pool overlaps with other one on this address space",
		Err:     errInjected,
	}
	s.NotErrorIs(mapCreateError(overlap), ErrNoAddressSpace)
}

func (s *NetplanSuite) TestOtherErrorsAreLeftAlone() {
	other := &CommandError{Command: "network create", Stderr: "boom", Err: errInjected}
	s.NotErrorIs(mapCreateError(other), ErrNoAddressSpace)
	plain := errors.New("plain")
	s.Equal(plain, mapCreateError(plain))
	s.NoError(mapCreateError(nil))
}

func (s *NetplanSuite) parse(doc string) netInfo {
	n, err := parseNetwork([]byte(doc))
	s.Require().NoError(err)
	return n
}
