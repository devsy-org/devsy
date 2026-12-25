package workspace

import (
	"context"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

type ProvisionedMachine struct {
	Machine    *providerpkg.Machine
	Created    bool
	AutoDelete bool
}

func ProvisionMachine(
	ctx context.Context,
	devsyConfig *config.Config,
	provider *ProviderWithOptions,
	workspace *providerpkg.Workspace,
) (ProvisionedMachine, error) {
	target := providerpkg.CloneWorkspace(workspace)
	single := provider.State != nil && provider.State.SingleMachine
	if single {
		target.Machine.ID = SingleMachineName(devsyConfig, provider.Config.Name)
	} else {
		target.Machine.ID = encoding.CreateNewUIDShort(target.ID)
	}
	result := ProvisionedMachine{AutoDelete: !single}
	if providerpkg.MachineExists(target.Context, target.Machine.ID) {
		machine, err := providerpkg.LoadMachineConfig(target.Context, target.Machine.ID)
		result.Machine = machine
		return result, err
	}
	machine, err := createManagedMachine(ctx, machineProvisionParams{
		devsyConfig: devsyConfig,
		provider:    provider,
		workspace:   target,
	})
	result.Machine, result.Created = machine, err == nil
	return result, err
}
