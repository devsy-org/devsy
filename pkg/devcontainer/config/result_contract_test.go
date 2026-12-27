package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSavedResultContract(t *testing.T) {
	for typ, fields := range map[reflect.Type][]string{
		reflect.TypeFor[Result](): {
			"DevContainerConfigWithPath",
			"MergedConfig",
			"SubstitutionContext",
			"ContainerDetails",
			"HostWarnings",
			"RecoveryContainer",
			"Error",
			"RecoveryAvailable",
			"UntrustedSettings",
			"DefaultRemotePath",
		},
		reflect.TypeFor[SubstitutionContext](): {
			"DevContainerID",
			"LocalWorkspaceFolder",
			"ContainerWorkspaceFolder",
			"Env",
			"WorkspaceMount",
			"Userns",
			"UidMap",
			"GidMap",
		},
		reflect.TypeFor[ContainerDetails](): {
			"ID",
			"Image",
			"ImageManifestDescriptor",
			"Created",
			"Dockerless",
			"ImageEntrypoint",
			"OutdatedBuilder",
			"LifecycleTopologyError",
			"State",
			"Config",
			"Mounts",
			"NetworkSettings",
		},
	} {
		require.ElementsMatch(t, fields, savedFields(typ),
			"%s is written to a file every user of the workspace can read: "+
				"add a field only if it holds nothing that must stay on the host", typ.Name())
	}
}

func savedFields(typ reflect.Type) []string {
	var names []string
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		names = append(names, name)
	}
	return names
}
