package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/stretchr/testify/require"
)

const (
	value4gb   = "4gb"
	value1tb   = "1tb"
	value512mb = "512mb"
	value1gb   = "1gb"
)

const (
	testPortRange = "3000-3002"
	testTouchHook = "touch /tmp/setup-test-marker"
)

func gpu(val string) *GPURequirement {
	return &GPURequirement{Value: val}
}

func hr(h *HostRequirements) *ImageMetadata {
	return &ImageMetadata{
		HostRequirements: h,
	}
}

func TestMergeHostRequirements_AllNil(t *testing.T) {
	entries := []*ImageMetadata{{}, {}, {}}
	got := mergeHostRequirements(entries)
	if got != nil {
		t.Fatalf("expected nil, got %+v", got)
	}
}

func TestMergeHostRequirements_SingleEntry(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{CPUs: 4, Memory: value8gb, Storage: "32gb", GPU: gpu(gpuTrue)}),
	}
	got := mergeHostRequirements(entries)
	if got == nil {
		t.Fatal("expected non-nil")
	}
	if got.CPUs != 4 {
		t.Errorf("CPUs = %d, want 4", got.CPUs)
	}
	if got.Memory != value8gb {
		t.Errorf("Memory = %q, want %q", got.Memory, value8gb)
	}
	if got.Storage != "32gb" {
		t.Errorf("Storage = %q, want %q", got.Storage, "32gb")
	}
	if got.GPU == nil || got.GPU.Value != gpuTrue {
		t.Errorf("GPU = %+v, want true", got.GPU)
	}
}

func TestMergeHostRequirements_MaxCPUs(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{CPUs: 2}),
		hr(&HostRequirements{CPUs: 8}),
		hr(&HostRequirements{CPUs: 4}),
	}
	got := mergeHostRequirements(entries)
	if got.CPUs != 8 {
		t.Errorf("CPUs = %d, want 8", got.CPUs)
	}
}

func TestMergeHostRequirements_MaxMemory(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{Memory: value4gb}),
		hr(&HostRequirements{Memory: value16gb}),
		hr(&HostRequirements{Memory: value8gb}),
	}
	got := mergeHostRequirements(entries)
	if got.Memory != value16gb {
		t.Errorf("Memory = %q, want %q", got.Memory, value16gb)
	}
}

func TestMergeHostRequirements_MaxStorage(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{Storage: "64gb"}),
		hr(&HostRequirements{Storage: value1tb}),
	}
	got := mergeHostRequirements(entries)
	if got.Storage != value1tb {
		t.Errorf("Storage = %q, want %q", got.Storage, value1tb)
	}
}

func TestMergeHostRequirements_MixedUnits(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{Memory: value512mb}),
		hr(&HostRequirements{Memory: value1gb}),
	}
	got := mergeHostRequirements(entries)
	if got.Memory != value1gb {
		t.Errorf("Memory = %q, want %q", got.Memory, value1gb)
	}
}

func TestMergeHostRequirements_GPUTrueBeatsOptional(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{GPU: gpu(gpuOptional)}),
		hr(&HostRequirements{GPU: gpu(gpuTrue)}),
	}
	got := mergeHostRequirements(entries)
	if got.GPU == nil || got.GPU.Value != gpuTrue {
		t.Errorf("GPU = %+v, want true", got.GPU)
	}
}

func TestMergeHostRequirements_GPUOptionalBeatsFalse(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{GPU: gpu(gpuFalse)}),
		hr(&HostRequirements{GPU: gpu(gpuOptional)}),
	}
	got := mergeHostRequirements(entries)
	if got.GPU == nil || got.GPU.Value != gpuOptional {
		t.Errorf("GPU = %+v, want optional", got.GPU)
	}
}

func TestMergeHostRequirements_GPUTrueBeatsFalse(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{GPU: gpu(gpuTrue)}),
		hr(&HostRequirements{GPU: gpu(gpuFalse)}),
	}
	got := mergeHostRequirements(entries)
	if got.GPU == nil || got.GPU.Value != gpuTrue {
		t.Errorf("GPU = %+v, want true", got.GPU)
	}
}

func TestMergeHostRequirements_GPUEmptyPreservesValue(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{GPU: gpu(gpuTrue)}),
		{},
	}
	got := mergeHostRequirements(entries)
	if got.GPU == nil || got.GPU.Value != gpuTrue {
		t.Errorf("GPU = %+v, want true", got.GPU)
	}
}

func TestMergeHostRequirements_MultiSource(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{CPUs: 2, Memory: value4gb}),
		hr(&HostRequirements{CPUs: 4, Storage: "64gb", GPU: gpu(gpuOptional)}),
		hr(&HostRequirements{Memory: value8gb, GPU: gpu(gpuTrue)}),
		hr(&HostRequirements{CPUs: 1, Storage: "128gb"}),
	}
	got := mergeHostRequirements(entries)
	if got.CPUs != 4 {
		t.Errorf("CPUs = %d, want 4", got.CPUs)
	}
	if got.Memory != value8gb {
		t.Errorf("Memory = %q, want %q", got.Memory, value8gb)
	}
	if got.Storage != "128gb" {
		t.Errorf("Storage = %q, want %q", got.Storage, "128gb")
	}
	if got.GPU == nil || got.GPU.Value != gpuTrue {
		t.Errorf("GPU = %+v, want true", got.GPU)
	}
}

func TestMergeHostRequirements_PartialFields(t *testing.T) {
	entries := []*ImageMetadata{
		hr(&HostRequirements{CPUs: 8}),
		hr(&HostRequirements{Memory: value16gb}),
		hr(&HostRequirements{Storage: value1tb}),
	}
	got := mergeHostRequirements(entries)
	if got.CPUs != 8 {
		t.Errorf("CPUs = %d, want 8", got.CPUs)
	}
	if got.Memory != value16gb {
		t.Errorf("Memory = %q, want %q", got.Memory, value16gb)
	}
	if got.Storage != value1tb {
		t.Errorf("Storage = %q, want %q", got.Storage, value1tb)
	}
}

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		input string
		want  uint64
	}{
		{"", 0},
		{"garbage", 0},
		{"1024", 1024},
		{"4kb", 4 * 1024},
		{value512mb, 512 * 1024 * 1024},
		{value8gb, 8 * 1024 * 1024 * 1024},
		{value1tb, 1024 * 1024 * 1024 * 1024},
		{"1.5gb", uint64(1.5 * 1024 * 1024 * 1024)},
		{"  16GB  ", 16 * 1024 * 1024 * 1024},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := parseByteSize(tt.input)
			if got != tt.want {
				t.Errorf("parseByteSize(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}

func TestMaxByteString(t *testing.T) {
	tests := []struct {
		a, b string
		want string
	}{
		{"", "", ""},
		{"", value8gb, value8gb},
		{value8gb, "", value8gb},
		{value4gb, value8gb, value8gb},
		{value8gb, value4gb, value8gb},
		{value512mb, value1gb, value1gb},
		{value1gb, value512mb, value1gb},
		{value1tb, "512gb", value1tb},
	}
	for _, tt := range tests {
		t.Run(tt.a+"_vs_"+tt.b, func(t *testing.T) {
			got := maxByteString(tt.a, tt.b)
			if got != tt.want {
				t.Errorf("maxByteString(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestExpandPortRange(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr bool
	}{
		{"single port", "8080", []string{"8080"}, false},
		{"host:port passthrough", "localhost:3000", []string{"localhost:3000"}, false},
		{
			"range expands", "3000-3005",
			[]string{"3000", "3001", "3002", "3003", "3004", "3005"},
			false,
		},
		{"single element range", "8080-8080", []string{"8080"}, false},
		{"start greater than end", "3005-3000", nil, true},
		{"negative start", "-1-3000", nil, true},
		{"non-numeric start", "abc-3000", nil, true},
		{"non-numeric end", "3000-xyz", nil, true},
		{"non-numeric single port", "abc", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandPortRange(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Errorf("expandPortRange(%q) expected error, got %v", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("expandPortRange(%q) unexpected error: %v", tt.input, err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("expandPortRange(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestMergeForwardPorts_RangeExpansion(t *testing.T) {
	entries := []*ImageMetadata{
		{
			ForwardPorts: []string{"8080", testPortRange},
		},
	}
	got := mergeForwardPorts(entries)
	want := []string{"8080", "3000", "3001", "3002"}
	if len(got) != len(want) {
		t.Fatalf("mergeForwardPorts = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("mergeForwardPorts[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestMergeForwardPorts_MixedRangesAndSinglePorts(t *testing.T) {
	entries := []*ImageMetadata{
		{
			ForwardPorts: []string{"8080", testPortRange, "localhost:9090"},
		},
	}
	got := mergeForwardPorts(entries)
	want := []string{"8080", "3000", "3001", "3002", "localhost:9090"}
	if len(got) != len(want) {
		t.Fatalf("mergeForwardPorts = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("mergeForwardPorts[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestMergeForwardPorts_DeduplicatesAcrossRanges(t *testing.T) {
	entries := []*ImageMetadata{
		{
			ForwardPorts: []string{testPortRange},
		},
		{
			ForwardPorts: []string{"3001-3003"},
		},
	}
	got := mergeForwardPorts(entries)
	want := []string{"3000", "3001", "3002", "3003"}
	if len(got) != len(want) {
		t.Fatalf("mergeForwardPorts = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("mergeForwardPorts[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestMergeForwardPorts_InvalidRangeSkipped(t *testing.T) {
	entries := []*ImageMetadata{
		{
			ForwardPorts: []string{"8080", "5000-4000", "9090"},
		},
	}
	got := mergeForwardPorts(entries)
	want := []string{"8080", "9090"}
	if len(got) != len(want) {
		t.Fatalf("mergeForwardPorts = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("mergeForwardPorts[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

const testLocalhostPort = "localhost:3000"

type forwardPortCase struct {
	name    string
	entries []*ImageMetadata
	want    types.StrIntArray
}

func forwardPortEntry(ports ...string) *ImageMetadata {
	return &ImageMetadata{ForwardPorts: ports}
}

func forwardPortOrderCases() []forwardPortCase {
	return []forwardPortCase{
		{"nil entries", nil, nil},
		{"empty entries", []*ImageMetadata{}, nil},
		{"entries without ports", []*ImageMetadata{forwardPortEntry(), forwardPortEntry()}, nil},
		{
			"order follows entries then ports",
			[]*ImageMetadata{forwardPortEntry("9000", "3000"), forwardPortEntry("5000")},
			types.StrIntArray{"9000", "3000", "5000"},
		},
		{
			"repeat across entries keeps the first",
			[]*ImageMetadata{forwardPortEntry("3000", "4000"), forwardPortEntry("4000", "3000")},
			types.StrIntArray{"3000", "4000"},
		},
		{
			"repeat inside one entry",
			[]*ImageMetadata{forwardPortEntry("3000", "3000")},
			types.StrIntArray{"3000"},
		},
		{
			"range after a single port skips the repeat",
			[]*ImageMetadata{forwardPortEntry("3001", testPortRange)},
			types.StrIntArray{"3001", "3000", "3002"},
		},
	}
}

func forwardPortFormCases() []forwardPortCase {
	return []forwardPortCase{
		{
			"bare number then localhost form is one port",
			[]*ImageMetadata{forwardPortEntry("3000", testLocalhostPort)},
			types.StrIntArray{"3000"},
		},
		{
			"localhost form then bare number is one port",
			[]*ImageMetadata{forwardPortEntry(testLocalhostPort), forwardPortEntry("3000")},
			types.StrIntArray{testLocalhostPort},
		},
		{
			"other host is a different port",
			[]*ImageMetadata{forwardPortEntry("3000", "db:3000", "db:3000")},
			types.StrIntArray{"3000", "db:3000"},
		},
		{
			"invalid entries are skipped and later ports kept",
			[]*ImageMetadata{forwardPortEntry("abc", "5000-4000", "8080")},
			types.StrIntArray{"8080"},
		},
		{
			"only invalid entries gives nil",
			[]*ImageMetadata{forwardPortEntry("abc", "5000-4000")},
			nil,
		},
	}
}

func TestMergeForwardPortsTable(t *testing.T) {
	cases := append(forwardPortOrderCases(), forwardPortFormCases()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeForwardPorts(tc.entries)
			if !slices.Equal(got, tc.want) {
				t.Errorf("mergeForwardPorts = %v, want %v", got, tc.want)
			}
			if (got == nil) != (tc.want == nil) {
				t.Errorf("mergeForwardPorts nil = %t, want %t", got == nil, tc.want == nil)
			}
		})
	}
}

func TestMergeLifestyleHooks_FeatureBeforeImage(t *testing.T) {
	featureHook := types.LifecycleHook{"feature-cmd": {"echo feature"}}
	imageHook := types.LifecycleHook{"image-cmd": {"echo image"}}

	// Simulate reversed entries as passed to mergeLifestyleHooks:
	// [devcontainer_config_entry, feature_entry]
	entries := []*ImageMetadata{
		{OnCreateCommand: imageHook},
		{OnCreateCommand: featureHook},
	}

	got := mergeLifestyleHooks(entries, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})

	if len(got) != 2 {
		t.Fatalf("expected 2 hooks, got %d", len(got))
	}
	if _, ok := got[0]["feature-cmd"]; !ok {
		t.Errorf("expected feature hook first, got %v", got[0])
	}
	if _, ok := got[1]["image-cmd"]; !ok {
		t.Errorf("expected image hook second, got %v", got[1])
	}
}

func TestMergeLifestyleHooks_AllHookTypes(t *testing.T) {
	featureHook := types.LifecycleHook{"feat": {"echo feat"}}
	imageHook := types.LifecycleHook{"img": {"echo img"}}

	entries := []*ImageMetadata{
		{
			OnCreateCommand:      imageHook,
			UpdateContentCommand: imageHook,
			PostCreateCommand:    imageHook,
			PostStartCommand:     imageHook,
			PostAttachCommand:    imageHook,
		},
		{
			OnCreateCommand:      featureHook,
			UpdateContentCommand: featureHook,
			PostCreateCommand:    featureHook,
			PostStartCommand:     featureHook,
			PostAttachCommand:    featureHook,
		},
	}

	hookExtractors := []struct {
		name string
		fn   func(e *ImageMetadata) types.LifecycleHook
	}{
		{"onCreateCommand", func(e *ImageMetadata) types.LifecycleHook {
			return e.OnCreateCommand
		}},
		{"updateContentCommand", func(e *ImageMetadata) types.LifecycleHook {
			return e.UpdateContentCommand
		}},
		{"postCreateCommand", func(e *ImageMetadata) types.LifecycleHook {
			return e.PostCreateCommand
		}},
		{"postStartCommand", func(e *ImageMetadata) types.LifecycleHook {
			return e.PostStartCommand
		}},
		{"postAttachCommand", func(e *ImageMetadata) types.LifecycleHook {
			return e.PostAttachCommand
		}},
	}

	for _, tc := range hookExtractors {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeLifestyleHooks(entries, tc.fn)
			if len(got) != 2 {
				t.Fatalf("expected 2 hooks, got %d", len(got))
			}
			if _, ok := got[0]["feat"]; !ok {
				t.Errorf("expected feature hook first, got %v", got[0])
			}
			if _, ok := got[1]["img"]; !ok {
				t.Errorf("expected image hook second, got %v", got[1])
			}
		})
	}
}

func TestMergeLifestyleHooks_EmptyEntries(t *testing.T) {
	got := mergeLifestyleHooks(nil, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})
	if got != nil {
		t.Fatalf("expected nil for nil entries, got %v", got)
	}

	got = mergeLifestyleHooks([]*ImageMetadata{}, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})
	if got != nil {
		t.Fatalf("expected nil for empty entries, got %v", got)
	}
}

func TestMergeLifestyleHooks_SingleEntry(t *testing.T) {
	hook := types.LifecycleHook{"cmd": {"echo hello"}}
	entries := []*ImageMetadata{
		{OnCreateCommand: hook},
	}

	got := mergeLifestyleHooks(entries, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})

	if len(got) != 1 {
		t.Fatalf("expected 1 hook, got %d", len(got))
	}
	if _, ok := got[0]["cmd"]; !ok {
		t.Errorf("expected hook, got %v", got[0])
	}
}

func TestMergeLifestyleHooks_SkipsEmpty(t *testing.T) {
	featureHook := types.LifecycleHook{"feat": {"echo feat"}}

	entries := []*ImageMetadata{
		{},
		{OnCreateCommand: featureHook},
		{},
	}

	got := mergeLifestyleHooks(entries, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})

	if len(got) != 1 {
		t.Fatalf("expected 1 hook, got %d", len(got))
	}
	if _, ok := got[0]["feat"]; !ok {
		t.Errorf("expected feature hook, got %v", got[0])
	}
}

func TestMergeLifestyleHooks_MultipleFeatures(t *testing.T) {
	imageHook := types.LifecycleHook{"img": {"echo img"}}
	feature1Hook := types.LifecycleHook{"feat1": {"echo feat1"}}
	feature2Hook := types.LifecycleHook{"feat2": {"echo feat2"}}

	// After ReverseSlice in MergeConfiguration, reversed entries are:
	// [devcontainer_config, feature2 (last applied), feature1 (first applied)]
	// mergeLifestyleHooks iterates entries[1:] backward (feat1, feat2),
	// then appends entries[0] (devcontainer_config)
	entries := []*ImageMetadata{
		{OnCreateCommand: imageHook},
		{OnCreateCommand: feature2Hook},
		{OnCreateCommand: feature1Hook},
	}

	got := mergeLifestyleHooks(entries, func(e *ImageMetadata) types.LifecycleHook {
		return e.OnCreateCommand
	})

	if len(got) != 3 {
		t.Fatalf("expected 3 hooks, got %d", len(got))
	}
	if _, ok := got[0]["feat1"]; !ok {
		t.Errorf("expected feature1 hook first, got %v", got[0])
	}
	if _, ok := got[1]["feat2"]; !ok {
		t.Errorf("expected feature2 hook second, got %v", got[1])
	}
	if _, ok := got[2]["img"]; !ok {
		t.Errorf("expected image hook last, got %v", got[2])
	}
}

func TestMergeConfigurationEnvironmentPrecedence(t *testing.T) {
	imageRemote := "image"
	projectRemote := "project"
	imageContainer := &ImageMetadata{
		RemoteEnv: map[string]*string{
			"SHARED_REMOTE": &imageRemote,
			"IMAGE_REMOTE":  &imageRemote,
			"UNSET_REMOTE":  &imageRemote,
		},
		NonComposeBase: NonComposeBase{ContainerEnv: map[string]string{
			"SHARED_CONTAINER": "image",
			"IMAGE_CONTAINER":  "image",
		}},
	}
	project := &DevContainerConfig{
		DevContainerConfigBase: DevContainerConfigBase{RemoteEnv: map[string]*string{
			"SHARED_REMOTE": &projectRemote,
			"UNSET_REMOTE":  nil,
		}},
		NonComposeBase: NonComposeBase{ContainerEnv: map[string]string{
			"SHARED_CONTAINER":  "project",
			"PROJECT_CONTAINER": "project",
		}},
	}

	merged, err := MergeConfiguration(project, []*ImageMetadata{imageContainer})
	require.NoError(t, err)
	require.Equal(t, "project", *merged.RemoteEnv["SHARED_REMOTE"])
	require.Equal(t, "image", *merged.RemoteEnv["IMAGE_REMOTE"])
	require.Contains(t, merged.RemoteEnv, "UNSET_REMOTE")
	require.Nil(t, merged.RemoteEnv["UNSET_REMOTE"])
	require.Equal(t, map[string]string{
		"SHARED_CONTAINER":  "project",
		"IMAGE_CONTAINER":   "image",
		"PROJECT_CONTAINER": "project",
	}, merged.ContainerEnv)
}

func TestEnvironmentLayersAndOverlay(t *testing.T) {
	layer := func(value string) *ImageMetadata {
		entry := &ImageMetadata{}
		entry.ContainerEnv = map[string]string{"SOURCE": value}
		entry.RemoteEnv = map[string]*string{"SOURCE": &value}
		return entry
	}
	project := &DevContainerConfig{}
	base := []*ImageMetadata{layer("base"), layer("later")}
	merged, err := MergeConfiguration(project, base)
	require.NoError(t, err)
	require.Equal(t, "later", merged.ContainerEnv["SOURCE"])
	require.Equal(t, "later", *merged.RemoteEnv["SOURCE"])

	project.ContainerEnv = layer("project").ContainerEnv
	project.RemoteEnv = layer("project").RemoteEnv
	overlay := layer("overlay")
	overlay.Overlay = true
	merged, err = MergeConfiguration(project, append([]*ImageMetadata{overlay}, base...))
	require.NoError(t, err)
	require.Equal(t, "overlay", merged.ContainerEnv["SOURCE"])
	require.Equal(t, "overlay", *merged.RemoteEnv["SOURCE"])
	require.Equal(t, "project", project.ContainerEnv["SOURCE"])
}

func TestMergeConfigurationLastMountForTargetWins(t *testing.T) {
	const configJSON = `{
		"image": "alpine",
		"mounts": [
			"type=volume,source=project-cache,target=/cache",
			"type=volume,source=project-tools,target=/tools",
			"type=volume,source=project-local-tools,target=/tools"
		]
	}`
	var cfg DevContainerConfig
	require.NoError(t, json.Unmarshal([]byte(configJSON), &cfg))
	var entries []*ImageMetadata
	require.NoError(t, json.Unmarshal([]byte(`[
		{"mounts":["type=volume,source=image-cache,target=/cache"]},
		{"mounts":["type=volume,source=feature-data,target=/data"]}
	]`), &entries))
	entries = append(entries, &ImageMetadata{NonComposeBase: cfg.NonComposeBase})

	merged, err := MergeConfiguration(&cfg, entries)
	require.NoError(t, err)
	require.Len(t, merged.Mounts, 3)
	byTarget := make(map[string]string, len(merged.Mounts))
	for _, mount := range merged.Mounts {
		byTarget[mount.Target] = mount.Source
	}
	require.Equal(t, map[string]string{
		"/cache": "project-cache",
		"/data":  "feature-data",
		"/tools": "project-local-tools",
	}, byTarget)
}

func TestMergeConfiguration_ShutdownActionDefault_ImageConfig(t *testing.T) {
	cfg := &DevContainerConfig{
		Image: "ubuntu:latest",
	}
	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged.ShutdownAction != ShutdownActionStopContainer {
		t.Errorf("ShutdownAction = %q, want %q", merged.ShutdownAction, ShutdownActionStopContainer)
	}
}

func TestMergeConfiguration_ShutdownActionDefault_ComposeConfig(t *testing.T) {
	cfg := &DevContainerConfig{
		DockerComposeFile: []string{"docker-compose.yml"},
		Service:           "app",
	}
	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged.ShutdownAction != ShutdownActionStopCompose {
		t.Errorf("ShutdownAction = %q, want %q", merged.ShutdownAction, ShutdownActionStopCompose)
	}
}

// TestMergeConfiguration_NilMetadata_PropagatesLifecycleHooks asserts that
// lifecycle commands declared directly in the user's devcontainer.json are
// carried into MergedDevContainerConfig even when no image metadata entries
// are supplied. Regression test for the case where `devsy config apply` (and other
// callers passing nil metadata) silently dropped the user's postCreateCommand.
func TestMergeConfiguration_NilMetadata_PropagatesLifecycleHooks(t *testing.T) {
	postCreate := types.LifecycleHook{"": {testTouchHook}}
	postStart := types.LifecycleHook{"": {"echo started"}}
	onCreate := types.LifecycleHook{"": {"echo onCreate"}}

	cfg := &DevContainerConfig{
		Image:             "alpine",
		OnCreateCommand:   onCreate,
		PostCreateCommand: postCreate,
		PostStartCommand:  postStart,
	}

	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(merged.PostCreateCommands) != 1 {
		t.Fatalf("PostCreateCommands = %v, want one entry", merged.PostCreateCommands)
	}
	if got := merged.PostCreateCommands[0][""]; len(got) != 1 ||
		got[0] != testTouchHook {
		t.Errorf("PostCreateCommands[0] = %v, want [touch /tmp/setup-test-marker]", got)
	}
	if len(merged.PostStartCommands) != 1 {
		t.Errorf("PostStartCommands = %v, want one entry", merged.PostStartCommands)
	}
	if len(merged.OnCreateCommands) != 1 {
		t.Errorf("OnCreateCommands = %v, want one entry", merged.OnCreateCommands)
	}
}

// TestMergeConfiguration_NilMetadata_ParsedFromJSONFile exercises the full
// parse-then-merge path used by `devsy config apply`'s loadConfig.
func TestMergeConfiguration_NilMetadata_ParsedFromJSONFile(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/devcontainer.json"
	if err := os.WriteFile(
		path,
		fmt.Appendf(nil, `{"image":"alpine","postCreateCommand":%q}`, testTouchHook),
		0o600,
	); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	cfg, err := ParseDevContainerJSONFile(context.Background(), path)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}

	if len(merged.PostCreateCommands) != 1 {
		t.Fatalf("PostCreateCommands = %v, want one entry", merged.PostCreateCommands)
	}
	cmds := merged.PostCreateCommands[0][""]
	if len(cmds) != 1 || cmds[0] != testTouchHook {
		t.Errorf("PostCreateCommands[0][\"\"] = %v, want [touch /tmp/setup-test-marker]", cmds)
	}
}

// TestMergeConfiguration_PropagatesOrigin verifies that the Origin of the input
// DevContainerConfig is preserved into the MergedDevContainerConfig. Downstream
// consumers (notably local feature path resolution) rely on Origin to resolve
// relative paths against the directory of the originating devcontainer.json,
// per https://containers.dev/implementors/features/.
func TestMergeConfiguration_PropagatesOrigin(t *testing.T) {
	cfg := &DevContainerConfig{
		Origin: "/abs/path/.devcontainer/devcontainer.json",
		Image:  "alpine",
	}
	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if merged.Origin != cfg.Origin {
		t.Errorf("merged.Origin = %q, want %q", merged.Origin, cfg.Origin)
	}
}

func TestMergeConfiguration_ShutdownActionExplicit_NotOverridden(t *testing.T) {
	cfg := &DevContainerConfig{
		ShutdownAction:    ShutdownActionNone,
		DockerComposeFile: []string{"docker-compose.yml"},
		Service:           "app",
	}
	merged, err := MergeConfiguration(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged.ShutdownAction != ShutdownActionNone {
		t.Errorf("ShutdownAction = %q, want %q", merged.ShutdownAction, ShutdownActionNone)
	}
}
