package netlimit

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const noNetwork = "none"

type endpoints map[string]endpoint

type endpoint struct {
	Aliases    []string          `json:"Aliases,omitempty"`
	Links      []string          `json:"Links,omitempty"`
	DriverOpts map[string]string `json:"DriverOpts,omitempty"`
	GwPriority int               `json:"GwPriority,omitempty"`
	IPAMConfig addressConfig     `json:"IPAMConfig,omitzero"`
}

type addressConfig struct {
	IPv4Address  string   `json:"IPv4Address,omitempty"`
	IPv6Address  string   `json:"IPv6Address,omitempty"`
	LinkLocalIPs []string `json:"LinkLocalIPs,omitempty"`
}

type containerNetworks struct {
	docker Docker
	id     string
}

func (n containerNetworks) set(ctx context.Context, current, wanted endpoints) error {
	_, wantNone := wanted[noNetwork]
	if _, hasNone := current[noNetwork]; hasNone && !wantNone {
		if err := n.disconnect(ctx, noNetwork); err != nil {
			return err
		}
		delete(current, noNetwork)
	}
	if wantNone {
		if err := n.leaveExtras(ctx, current, wanted); err != nil {
			return err
		}
	}
	if err := n.joinNetworks(ctx, current, wanted); err != nil {
		return err
	}
	if wantNone {
		return nil
	}
	return n.leaveExtras(ctx, current, wanted)
}

func (n containerNetworks) leaveExtras(ctx context.Context, current, wanted endpoints) error {
	for _, name := range slices.Sorted(maps.Keys(current)) {
		if _, keep := wanted[name]; !keep {
			if err := n.disconnect(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n containerNetworks) joinNetworks(ctx context.Context, current, wanted endpoints) error {
	for _, name := range slices.Sorted(maps.Keys(wanted)) {
		next := wanted[name]
		if prior, joined := current[name]; joined {
			if slices.Equal(prior.Aliases, next.Aliases) {
				continue
			}
			if err := n.disconnect(ctx, name); err != nil {
				return err
			}
		}
		if err := n.connect(ctx, name, next); err != nil {
			return err
		}
	}
	return nil
}

func (n containerNetworks) disconnect(ctx context.Context, name string) error {
	_, err := n.docker.Run(ctx, nil, "network", "disconnect", "--force", name, n.id)
	if err != nil {
		return fmt.Errorf("leave network %s: %w", name, err)
	}
	return nil
}

func (n containerNetworks) connect(ctx context.Context, name string, e endpoint) error {
	args := append(e.connectArgs(), name, n.id)
	if _, err := n.docker.Run(ctx, nil, args...); err != nil {
		return fmt.Errorf("join network %s: %w", name, err)
	}
	return nil
}

func (e endpoint) connectArgs() []string {
	args := []string{"network", "connect"}
	for _, alias := range e.Aliases {
		args = append(args, "--alias", csvValue(alias))
	}
	for _, link := range e.Links {
		args = append(args, "--link", link)
	}
	for _, key := range slices.Sorted(maps.Keys(e.DriverOpts)) {
		args = append(args, "--driver-opt", csvValue(key+"="+e.DriverOpts[key]))
	}
	if e.GwPriority != 0 {
		args = append(args, "--gw-priority", strconv.Itoa(e.GwPriority))
	}
	return e.IPAMConfig.addArgs(args)
}

func csvValue(value string) string {
	if strings.ContainsAny(value, ",\"\r\n") {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return value
}

func (a addressConfig) addArgs(args []string) []string {
	if a.IPv4Address != "" {
		args = append(args, "--ip", a.IPv4Address)
	}
	if a.IPv6Address != "" {
		args = append(args, "--ip6", a.IPv6Address)
	}
	for _, ip := range a.LinkLocalIPs {
		args = append(args, "--link-local-ip", ip)
	}
	return args
}
