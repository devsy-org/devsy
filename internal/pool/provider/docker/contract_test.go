package docker

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
)

// simProvider pairs a Provider with the simulated daemon behind it so the
// harness can reach the daemon.
type simProvider struct {
	*Provider
	d *daemon
}

func TestContractAgainstTheSimulatedDaemon(t *testing.T) {
	providertest.RunContract(t, providertest.Harness{
		New: func(*testing.T) provider.Provider {
			d := &daemon{}
			return &simProvider{Provider: fast(d), d: d}
		},
		Seed: func(_ *testing.T, p provider.Provider, r provider.Resource) {
			p.(*simProvider).d.seed(r.Kind, r.Name, r.Labels)
		},
		OnNextCall: func(_ *testing.T, p provider.Provider, fn func()) {
			d := p.(*simProvider).d
			d.mu.Lock()
			defer d.mu.Unlock()
			d.once = fn
		},
		Inventory: func(_ *testing.T, p provider.Provider) []provider.Resource {
			return p.(*simProvider).d.inventory()
		},
		Workspace: func(_ *testing.T, p provider.Provider, pool, id string) providertest.WorkspaceState {
			return p.(*simProvider).d.workspaceState(pool, id)
		},
		ScriptExec: func(p provider.Provider, result provider.ExecResult, err error) {
			p.(*simProvider).d.exec = func(context.Context) (provider.ExecResult, error) {
				return result, err
			}
		},
		PrepareEgress: prepareSimulatedContractEgress,
	})
}

func prepareSimulatedContractEgress(t *testing.T, p provider.Provider, spec *provider.Spec) {
	t.Helper()
	sim := p.(*simProvider)
	harness := &ProviderSuite{p: sim.Provider, d: sim.d}
	harness.SetT(t)
	sim.waitReady = readyImmediately
	sim.stateDir = filepath.Join(shortEgressDir(t), "s")
	spec.Egress = egressTestSpec().Egress
	harness.openReadyTestChannel(spec)
}
