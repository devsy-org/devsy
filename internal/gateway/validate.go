package gateway

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/pkg/config"
)

var (
	accountPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	hostLabelRegexp = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

// ParseListenAddress validates an explicit IP:port bind address. A port scan
// to dodge a collision is never performed, so the port must be exact.
func ParseListenAddress(addr string) (netip.AddrPort, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("listen address must be IP:port: %w", err)
	}
	if ap.Addr().Zone() != "" {
		return netip.AddrPort{}, errors.New("listen address must not include a zone")
	}
	port := int(ap.Port())
	if port < minPort || port > maxPort {
		return netip.AddrPort{}, fmt.Errorf("port must be %d-%d", minPort, maxPort)
	}
	if port == reservedPort {
		return netip.AddrPort{}, fmt.Errorf("port %d is reserved", reservedPort)
	}

	return ap, nil
}

// IsLoopbackListen reports whether the address accepts local clients only.
func IsLoopbackListen(addr string) bool {
	ap, err := netip.ParseAddrPort(addr)

	return err == nil && ap.Addr().IsLoopback()
}

// ValidateAdvertisedHost checks the host name clients are told to dial. It is
// a bare host name or IP, never a wildcard address.
func ValidateAdvertisedHost(host string) error {
	if host == "" {
		return nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return errors.New("advertised host must not include an IPv6 zone")
		}
		if ip.IsUnspecified() {
			return errors.New("advertised host must be a specific address, not a wildcard")
		}

		return nil
	}

	return validateHostname(host)
}

func validateHostname(host string) error {
	if len(host) > 253 || strings.ContainsAny(host, ":/@ ") {
		return errors.New("advertised host must be a host name or IP address")
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostLabelRegexp.MatchString(label) {
			return fmt.Errorf("advertised host %q is not a valid host name", host)
		}
	}

	return nil
}

// ValidAccount reports whether name is a plausible, non-root account name.
func ValidAccount(name string) error {
	if name == "root" {
		return errors.New("the root account cannot be shared")
	}
	if !accountPattern.MatchString(name) {
		return fmt.Errorf("invalid container user %q", name)
	}

	return nil
}

func validateLabel(label string) error {
	if label == "" || len(label) > maxLabelLen {
		return fmt.Errorf("label must be 1-%d characters", maxLabelLen)
	}
	for _, r := range label {
		if !unicode.IsPrint(r) {
			return errors.New("label contains a control character")
		}
	}

	return nil
}

// validateContextName accepts every context name the rest of the repo accepts
// as one safe path component, including legacy names (non-ASCII, spaces), so a
// user in such a context can still be granted access.
func validateContextName(name string) error {
	if err := config.ValidateContextPathName(name); err != nil {
		return fmt.Errorf("invalid context name %q: %w", name, err)
	}

	return nil
}

func validateUID(uid string) error {
	if uid == "" || len(uid) > 128 || strings.ContainsFunc(uid, unicode.IsSpace) {
		return errors.New("invalid workspace uid")
	}

	return nil
}

// Validate checks a whole policy. It is run on every load and before every
// write, so a bad file never becomes active state.
func (p *Policy) Validate() error {
	if p.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: %d", ErrUnsupportedSchema, p.SchemaVersion)
	}
	if err := p.Gateway.validate(); err != nil {
		return err
	}
	if len(p.Grants) > MaxGrants || len(p.Workspaces) > MaxGrants {
		return fmt.Errorf("policy exceeds %d records", MaxGrants)
	}
	if err := p.validateWorkspaces(); err != nil {
		return err
	}

	return p.validateGrants()
}

func (s Settings) validate() error {
	if !gatewayIDPattern.MatchString(s.ID) {
		return errors.New("invalid gateway id")
	}
	if _, err := ParseListenAddress(s.ListenAddress); err != nil {
		return err
	}
	if s.Generation == 0 {
		return errors.New("gateway generation must be positive")
	}

	return ValidateAdvertisedHost(s.AdvertisedHost)
}

func (p *Policy) validateWorkspaces() error {
	seen := make(map[string]bool, len(p.Workspaces))
	for _, w := range p.Workspaces {
		if err := validateContextName(w.Context); err != nil {
			return err
		}
		if err := validateUID(w.WorkspaceUID); err != nil {
			return err
		}
		key := w.Context + "\x00" + w.WorkspaceUID
		if seen[key] {
			return errors.New("duplicate workspace access record")
		}
		seen[key] = true
	}

	return nil
}

func (p *Policy) validateGrants() error {
	seen := make(map[string]bool, len(p.Grants))
	for _, g := range p.Grants {
		if err := g.validate(); err != nil {
			return fmt.Errorf("grant %q: %w", g.ID, err)
		}
		if seen[g.ID] {
			return fmt.Errorf("duplicate grant id %q", g.ID)
		}
		seen[g.ID] = true
	}

	return nil
}

func (g Grant) validate() error {
	if !grantIDPattern.MatchString(g.ID) {
		return errors.New("invalid grant id")
	}
	if err := g.validateBinding(); err != nil {
		return err
	}
	if g.Revoked && g.Enabled {
		return errors.New("a revoked grant cannot be enabled")
	}
	if g.Generation == 0 {
		return errors.New("grant generation must be positive")
	}
	if _, err := ParseStoredKey(g.PublicKey, g.Fingerprint); err != nil {
		return err
	}

	return validateLabel(g.Label)
}

func (g Grant) validateBinding() error {
	if err := validateContextName(g.Context); err != nil {
		return err
	}
	if err := validateUID(g.WorkspaceUID); err != nil {
		return err
	}
	if err := ValidAccount(g.RunAsUser); err != nil {
		return err
	}
	if g.UID <= 0 || g.GID <= 0 {
		return errors.New("grant must carry a verified non-root uid and gid")
	}

	return nil
}

// HostPort splits a validated listen address for display.
func HostPort(addr string) (string, string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, ""
	}

	return host, port
}
