package config

import (
	"reflect"
	"testing"
)

func configWithBuild(build *ConfigBuildOptions) *DevContainerConfig {
	return &DevContainerConfig{DockerfileContainer: DockerfileContainer{Build: build}}
}

func configWithHostRequirements(h *HostRequirements) *DevContainerConfig {
	return &DevContainerConfig{DevContainerConfigBase: DevContainerConfigBase{HostRequirements: h}}
}

type buildMergeCase struct {
	name   string
	parent *ConfigBuildOptions
	child  *ConfigBuildOptions
	want   *ConfigBuildOptions
}

var buildMergeCases = []buildMergeCase{
	{name: "neither sets build"},
	{
		name:   "parent only",
		parent: &ConfigBuildOptions{Dockerfile: "p", Args: map[string]string{"A": "1"}},
		want:   &ConfigBuildOptions{Dockerfile: "p", Args: map[string]string{"A": "1"}},
	},
	{
		name:  "child only",
		child: &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"B": "2"}},
		want:  &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"B": "2"}},
	},
	{
		name: "both set merges args and replaces the other fields",
		parent: &ConfigBuildOptions{
			Dockerfile: "p", Context: "pc", Target: "pt", Options: []string{"--p"},
			Args: map[string]string{"A": "1", "V": "old"},
		},
		child: &ConfigBuildOptions{
			Dockerfile: "c",
			Args:       map[string]string{"V": "new", "B": "2"},
		},
		want: &ConfigBuildOptions{
			Dockerfile: "c",
			Args:       map[string]string{"A": "1", "V": "new", "B": "2"},
		},
	},
	{
		name:   "both set without args",
		parent: &ConfigBuildOptions{Dockerfile: "p"},
		child:  &ConfigBuildOptions{Dockerfile: "c"},
		want:   &ConfigBuildOptions{Dockerfile: "c"},
	},
	{
		name:   "both set with an empty parent args map",
		parent: &ConfigBuildOptions{Dockerfile: "p", Args: map[string]string{}},
		child:  &ConfigBuildOptions{Dockerfile: "c"},
		want:   &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{}},
	},
	{
		name:   "both set with parent args only",
		parent: &ConfigBuildOptions{Dockerfile: "p", Args: map[string]string{"A": "1"}},
		child:  &ConfigBuildOptions{Dockerfile: "c"},
		want:   &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"A": "1"}},
	},
	{
		name:   "both set with child args only",
		parent: &ConfigBuildOptions{Dockerfile: "p"},
		child:  &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"B": "2"}},
		want:   &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"B": "2"}},
	},
}

func TestMergeNestedStructs_Build(t *testing.T) {
	for _, tt := range buildMergeCases {
		t.Run(tt.name, func(t *testing.T) {
			result, child := configWithBuild(tt.parent), configWithBuild(tt.child)

			mergeNestedStructs(result, child)

			if !reflect.DeepEqual(result.Build, tt.want) {
				t.Errorf("Build: got %+v, want %+v", result.Build, tt.want)
			}
		})
	}
}

// The merged build is the child's own value, so merging rewrites the child's
// Args. Callers hand the child over and do not read it afterwards.
func TestMergeNestedStructs_BuildAliasesTheChild(t *testing.T) {
	parentArgs := map[string]string{"A": "1"}
	childBuild := &ConfigBuildOptions{Dockerfile: "c", Args: map[string]string{"B": "2"}}
	result := configWithBuild(&ConfigBuildOptions{Dockerfile: "p", Args: parentArgs})
	child := configWithBuild(childBuild)

	mergeNestedStructs(result, child)

	if result.Build != childBuild {
		t.Error("expected the merged build to be the child's Build value")
	}
	if want := map[string]string{"A": "1", "B": "2"}; !reflect.DeepEqual(childBuild.Args, want) {
		t.Errorf("child Args: got %v, want %v", childBuild.Args, want)
	}
	if want := map[string]string{"A": "1"}; !reflect.DeepEqual(parentArgs, want) {
		t.Errorf("parent Args must not change: got %v, want %v", parentArgs, want)
	}
}

func TestMergeNestedStructs_HostRequirements(t *testing.T) {
	parent := &HostRequirements{CPUs: 2}
	child := &HostRequirements{CPUs: 8, Memory: "16gb"}
	tests := []struct {
		name          string
		parent, child *HostRequirements
		want          *HostRequirements
	}{
		{name: "neither sets them"},
		{name: "parent only", parent: parent, want: parent},
		{name: "child replaces the parent", parent: parent, child: child, want: child},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, c := configWithHostRequirements(tt.parent), configWithHostRequirements(tt.child)

			mergeNestedStructs(result, c)

			if result.HostRequirements != tt.want {
				t.Errorf("HostRequirements: got %+v, want %+v", result.HostRequirements, tt.want)
			}
		})
	}
}
