package workspace

import (
	"os"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

func listProviderConfigs[T any](
	contextName string,
	getDir func(string) (string, error),
	load func(string, string) (*T, error),
	onLoadErr func(string, error),
) ([]*T, error) {
	dir, err := getDir(contextName)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	items := []*T{}
	for _, entry := range entries {
		item, err := load(contextName, entry.Name())
		if err != nil {
			onLoadErr(entry.Name(), err)
			continue
		}

		items = append(items, item)
	}

	return items, nil
}

func ListPlatformInstances(
	devsyConfig *config.Config,
) ([]*provider2.PlatformInstance, error) {
	return listProviderConfigs(
		devsyConfig.DefaultContext,
		provider2.GetPlatformInstancesDir,
		provider2.LoadPlatformInstanceConfig,
		func(name string, err error) {
			log.Warnf("could not load platform instance: instance=%s, error=%v", name, err)
		},
	)
}

func FindProviderPlatformInstance(
	platformInstances []*provider2.PlatformInstance,
	providerName string,
) (*provider2.PlatformInstance, bool) {
	for _, instance := range platformInstances {
		if instance.Provider == providerName {
			return instance, true
		}
	}

	return nil, false
}
