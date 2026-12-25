package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	scopeLocal  = "local"
	iccDisabled = "false"
	optICC      = "com.docker.network.bridge.enable_icc"
	optMasq     = "com.docker.network.bridge.enable_ip_masquerade"
	optGateway  = "com.docker.network.bridge.gateway_mode_ipv4"
	isolated    = "isolated"
	driverNet   = "bridge"
	proxyPort   = 3128
)

func bridgeName(pool string) string {
	return resourcePrefix + pool + "-out"
}

// ErrNoAddressSpace reports that Docker has no address pool left for another
// network. A default Docker Engine has pools for about 30 networks, so a pool
// with many live sessions reaches this. The fix is a wider
// default-address-pools setting in the daemon config.
var ErrNoAddressSpace = errors.New(
	"docker has no address pool left for another network; widen default-address-pools in the daemon config",
)

var errIsolationOptions = errors.New(
	"enforced session network must have only isolated IPv4 gateway mode",
)

// netInfo is the part of docker network inspect the network plan reads.
type netInfo struct {
	ID       string            `json:"Id"`
	Name     string            `json:"Name"`
	Driver   string            `json:"Driver"`
	Internal bool              `json:"Internal"`
	Scope    string            `json:"Scope"`
	Attach   bool              `json:"Attachable"`
	Ingress  bool              `json:"Ingress"`
	CfgOnly  bool              `json:"ConfigOnly"`
	CfgFrom  configFrom        `json:"ConfigFrom"`
	IPv6     bool              `json:"EnableIPv6"`
	Options  map[string]string `json:"Options"`
	Labels   map[string]string `json:"Labels"`
	IPAM     ipam              `json:"IPAM"`
	// Containers lists the endpoints attached right now, keyed by container ID.
	Containers map[string]netEndpoint `json:"Containers"`
}

type netEndpoint struct {
	Name        string `json:"Name"`
	EndpointID  string `json:"EndpointID"`
	MacAddress  string `json:"MacAddress"`
	IPv4Address string `json:"IPv4Address"`
	IPv6Address string `json:"IPv6Address"`
}

type configFrom struct {
	Network string `json:"Network"`
}

type ipam struct {
	Config []ipamConfig `json:"Config"`
}

type ipamConfig struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway"`
}

// subnet is one IPv4 network and the gateway address Docker holds in it.
type subnet struct {
	prefix  netip.Prefix
	gateway netip.Addr
}

func parseNetwork(raw []byte) (netInfo, error) {
	var in netInfo
	if err := json.Unmarshal(raw, &in); err != nil {
		return netInfo{}, fmt.Errorf("docker network inspect: %w", err)
	}
	return in, nil
}

// subnet returns the network's one IPv4 subnet. A network with no subnet, with
// more than one, or with IPv6 is refused, because the address plan assumes a
// single IPv4 range.
func (n netInfo) subnet() (subnet, error) {
	return n.ipv4Subnet(false)
}

func (n netInfo) ipv4Subnet(allowNoGateway bool) (subnet, error) {
	if n.IPv6 {
		return subnet{}, errors.New("network has IPv6 enabled")
	}
	if len(n.IPAM.Config) != 1 {
		return subnet{}, fmt.Errorf("network has %d subnets, want 1", len(n.IPAM.Config))
	}
	return n.IPAM.Config[0].parse(allowNoGateway)
}

func (c ipamConfig) parse(allowNoGateway bool) (subnet, error) {
	prefix, err := netip.ParsePrefix(c.Subnet)
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return subnet{}, errors.New("network subnet is not a canonical IPv4 CIDR")
	}
	gw, err := parseGateway(c.Gateway, prefix, allowNoGateway)
	return subnet{prefix: prefix, gateway: gw}, err
}

func parseGateway(value string, prefix netip.Prefix, allowNoGateway bool) (netip.Addr, error) {
	if allowNoGateway && value == "" {
		return netip.Addr{}, nil
	}
	gw, err := netip.ParseAddr(value)
	if err != nil || !gw.Is4() || !prefix.Contains(gw) {
		return netip.Addr{}, errors.New("network gateway is not inside its subnet")
	}
	return gw, nil
}

// checkBridge verifies a network is the pool's shared outbound bridge: it
// carries the pool's shared label and no session label, has the bridge name,
// is a plain bridge that is not internal, blocks traffic between its
// containers, keeps masquerade on and has one IPv4 subnet and no IPv6.
// A network that fails any of this is never adopted.
func (n netInfo) checkBridge(pool string) error {
	if err := n.checkBridgeIdentity(pool); err != nil {
		return err
	}
	if err := n.checkBridgeSettings(); err != nil {
		return err
	}
	_, err := n.subnet()
	return err
}

// checkBridgeSettings accepts only the options the provider sets itself, so
// an option that reroutes or exposes the bridge is refused by default.
func (n netInfo) checkBridgeSettings() error {
	switch {
	case n.Driver != driverNet:
		return fmt.Errorf("outbound network driver is %q, want %q", n.Driver, driverNet)
	case n.Internal:
		return errors.New("outbound network is internal and has no route out")
	case !n.plainLocal():
		return errors.New("outbound network is not a plain local bridge")
	case n.Options[optICC] != iccDisabled:
		return errors.New("outbound network allows traffic between containers")
	}
	return n.checkBridgeOptions()
}

func (n netInfo) plainLocal() bool {
	return n.Scope == scopeLocal && !n.Attach && !n.Ingress && !n.CfgOnly && n.CfgFrom.Network == ""
}

func (n netInfo) checkBridgeOptions() error {
	for key, value := range n.Options {
		switch {
		case key == optICC && value == iccDisabled:
		case key == optMasq && value == "true":
		default:
			return fmt.Errorf("outbound network has the unexpected option %q", key)
		}
	}
	return nil
}

func (n netInfo) checkBridgeIdentity(pool string) error {
	if pool == "" {
		return errors.New("outbound network pool name is empty")
	}
	if n.Name != bridgeName(pool) {
		return errors.New("outbound network name does not match")
	}
	if n.Labels[provider.LabelShared] != pool {
		return errors.New("outbound network does not carry this pool's shared label")
	}
	if _, ok := n.Labels[provider.LabelPool]; ok {
		return errors.New("outbound network carries a session pool label")
	}
	return nil
}

func (p *Provider) inspectSessionNet(
	ctx context.Context,
	uid string,
	s scope,
	enforced bool,
) (netInfo, error) {
	raw, err := p.docker.Run(ctx, kindNetwork, "inspect", "--format", "{{json .}}", "--", uid)
	if err != nil {
		return netInfo{}, err
	}
	n, err := parseNetwork(raw)
	if err != nil {
		return netInfo{}, err
	}
	if n.ID != uid {
		return netInfo{}, errors.New("session network identity does not match")
	}
	return n, n.checkInternal(s.pool, s.session, enforced)
}

// checkInternal verifies a session network before it is used for egress.
func (n netInfo) checkInternal(pool, id string, enforced bool) error {
	if err := n.checkInternalIdentity(pool, id); err != nil {
		return err
	}
	switch {
	case n.Driver != driverNet || !n.plainLocal():
		return errors.New("session network is not a plain local bridge")
	case !n.Internal:
		return errors.New("session network is not internal")
	}
	if err := n.checkInternalOptions(enforced); err != nil {
		return err
	}
	_, err := n.ipv4Subnet(enforced)
	return err
}

func (n netInfo) checkInternalOptions(enforced bool) error {
	switch {
	case enforced && (len(n.Options) != 1 || n.Options[optGateway] != isolated):
		return errIsolationOptions
	case !enforced && len(n.Options) != 0:
		return errors.New("session network has unexpected options")
	}
	return nil
}

func (n netInfo) checkInternalIdentity(pool, id string) error {
	switch {
	case !session.OwnsID(pool, id):
		return errors.New("session network ID is not owned by the pool")
	case n.Name != resourcePrefix+id:
		return errors.New("session network name does not match")
	case n.Labels[provider.LabelPool] != pool:
		return errors.New("session network pool label does not match")
	case n.Labels[provider.LabelSession] != id:
		return errors.New("session network session label does not match")
	}
	return nil
}

type containerEndpoint struct {
	NetworkID string
	IPAddress string
}

type containerNetworkSettings struct {
	Networks map[string]containerEndpoint
}

// parseSidecarAddress reads Docker's assigned address from a single container
// inspect result. The sidecar may also be attached to the outbound bridge.
func parseSidecarAddress(raw []byte, networkID string, s subnet) (netip.Addr, error) {
	var inspected []struct {
		NetworkSettings containerNetworkSettings
	}
	if err := json.Unmarshal(raw, &inspected); err != nil {
		return netip.Addr{}, fmt.Errorf("docker container inspect: %w", err)
	}
	if len(inspected) != 1 || networkID == "" {
		return netip.Addr{}, errors.New("sidecar inspect needs one container and a network ID")
	}

	var ip string
	var matches int
	for _, endpoint := range inspected[0].NetworkSettings.Networks {
		if endpoint.NetworkID == networkID {
			ip = endpoint.IPAddress
			matches++
		}
	}
	if matches != 1 {
		return netip.Addr{}, errors.New("sidecar must have one session network endpoint")
	}
	return s.parseSidecarIPv4(ip)
}

func (s subnet) parseSidecarIPv4(ip string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() || !s.prefix.Contains(addr) || addr == s.gateway {
		return netip.Addr{}, errors.New(
			"sidecar needs a non-gateway IPv4 address in the session subnet",
		)
	}
	return addr, nil
}

// bindAddress is the proxy's listen address inside the sidecar.
func bindAddress(a netip.Addr) string {
	return netip.AddrPortFrom(a, proxyPort).String()
}

// alwaysDeny lists what the proxy must never dial: every subnet of the pool's
// session networks, the outbound bridge with its gateway, and the sidecar's
// own interface networks. The result is sorted and has no duplicates.
func alwaysDeny(sessionNets []subnet, bridge subnet) []string {
	seen := map[netip.Prefix]bool{}
	for _, n := range append(slices.Clone(sessionNets), bridge) {
		seen[n.prefix] = true
		if n.gateway.IsValid() {
			seen[netip.PrefixFrom(n.gateway, 32)] = true
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p.String())
	}
	slices.Sort(out)
	return out
}

// mapCreateError turns Docker's out-of-address-space failure into
// ErrNoAddressSpace and leaves any other error alone.
func mapCreateError(err error) error {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return err
	}
	text := strings.ToLower(ce.Stderr)
	for _, capacity := range capacityMessages {
		if strings.Contains(text, capacity) {
			return errors.Join(ErrNoAddressSpace, err)
		}
	}
	return err
}

// capacityMessages are Docker's out-of-pool errors: the first from Docker 27
// and later, the second from Docker 23 to 26.
var capacityMessages = []string{
	"all predefined address pools have been fully subnetted",
	"could not find an available, non-overlapping ipv4 address pool",
}
