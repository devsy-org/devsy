package config

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/internal/types"
)

const (
	gpuTrue     = "true"
	gpuFalse    = "false"
	gpuOptional = "optional"
)

func MergeExtraRemoteEnv(
	ctx context.Context,
	mergedConfig *MergedDevContainerConfig,
	extraConfigPath string,
) error {
	if extraConfigPath == "" {
		return nil
	}
	extraConfig, err := ParseDevContainerJSONFile(ctx, extraConfigPath)
	if err != nil {
		return err
	}
	MergeExtraRemoteEnvConfig(mergedConfig, extraConfig)
	return nil
}

func MergeExtraRemoteEnvConfig(
	mergedConfig *MergedDevContainerConfig,
	extraConfig *DevContainerConfig,
) {
	if extraConfig == nil || len(extraConfig.RemoteEnv) == 0 {
		return
	}
	if mergedConfig.RemoteEnv == nil {
		mergedConfig.RemoteEnv = make(map[string]*string)
	}
	maps.Copy(mergedConfig.RemoteEnv, extraConfig.RemoteEnv)
}

func MergeConfiguration(
	config *DevContainerConfig,
	imageMetadataEntries []*ImageMetadata,
) (*MergedDevContainerConfig, error) {
	imageMetadataEntries = ensureImageMetadataEntries(config, imageMetadataEntries)

	customizations := collectCustomizations(imageMetadataEntries)

	copiedConfig := CloneDevContainerConfig(config)

	// reverse the order
	reversed := ReverseSlice(imageMetadataEntries)

	mergedConfig := newMergedDevContainerConfig(copiedConfig, customizations)

	// adjust config
	mergeRuntimeFields(mergedConfig, reversed)
	mergedConfig.Mounts = MergeMounts(imageMetadataEntries)
	mergeLifecycleHookFields(mergedConfig, reversed)
	mergeUserFields(mergedConfig, reversed)
	mergeEnvironment(mergedConfig, imageMetadataEntries, copiedConfig)
	mergePortsAndShutdownFields(mergedConfig, reversed, copiedConfig)

	return mergedConfig, nil
}

// ensureImageMetadataEntries synthesizes an ImageMetadata entry from the
// supplied config when no image metadata entries are provided, so that
// lifecycle hooks, customizations, mounts, etc. declared directly in the
// devcontainer.json still propagate through the merge. Callers that build a
// proper metadata chain (single image, compose, etc.) call
// AddConfigToImageMetadata first and pass a non-empty list, in which case the
// user config is already represented there.
func ensureImageMetadataEntries(
	config *DevContainerConfig,
	imageMetadataEntries []*ImageMetadata,
) []*ImageMetadata {
	if len(imageMetadataEntries) != 0 || config == nil {
		return imageMetadataEntries
	}
	userMetadata := &ImageMetadata{}
	userMetadata.DevContainerConfigBase = config.DevContainerConfigBase
	userMetadata.DevContainerActions = config.DevContainerActions
	userMetadata.NonComposeBase = config.NonComposeBase
	return []*ImageMetadata{userMetadata}
}

func newMergedDevContainerConfig(
	copiedConfig *DevContainerConfig,
	customizations map[string][]any,
) *MergedDevContainerConfig {
	return &MergedDevContainerConfig{
		Customizations:         customizations,
		DevContainerConfigBase: copiedConfig.DevContainerConfigBase,
		NonComposeBase:         copiedConfig.NonComposeBase,
		ImageContainer:         copiedConfig.ImageContainer,
		ComposeContainer:       copiedConfig.ComposeContainer,
		DockerfileContainer:    copiedConfig.DockerfileContainer,
		// Origin must be preserved so downstream consumers (e.g. local feature
		// path resolution per https://containers.dev/implementors/features/)
		// can resolve relative paths against the directory of the originating
		// devcontainer.json file.
		Origin: copiedConfig.Origin,
	}
}

func mergeInit(entries []*ImageMetadata) *bool {
	var value *bool
	for _, entry := range entries {
		if entry.Init != nil {
			value = entry.Init
			if *value {
				return value
			}
		}
	}
	return value
}

func mergeRuntimeFields(mergedConfig *MergedDevContainerConfig, reversed []*ImageMetadata) {
	mergedConfig.Init = mergeInit(reversed)
	mergedConfig.Privileged = some(
		reversed,
		func(entry *ImageMetadata) *bool { return entry.Privileged },
	)
	mergedConfig.CapAdd = unique(
		unionOrNil(reversed, func(entry *ImageMetadata) []string { return entry.CapAdd }),
	)
	mergedConfig.SecurityOpt = unique(
		unionOrNil(reversed, func(entry *ImageMetadata) []string { return entry.SecurityOpt }),
	)
	mergedConfig.Entrypoints = collectOrNil(
		reversed,
		func(entry *ImageMetadata) string { return entry.Entrypoint },
	)
}

func mergeLifecycleHookFields(mergedConfig *MergedDevContainerConfig, reversed []*ImageMetadata) {
	mergedConfig.OnCreateCommands = mergeLifestyleHooks(
		reversed,
		func(entry *ImageMetadata) types.LifecycleHook { return entry.OnCreateCommand },
	)
	mergedConfig.UpdateContentCommands = mergeLifestyleHooks(
		reversed,
		func(entry *ImageMetadata) types.LifecycleHook { return entry.UpdateContentCommand },
	)
	mergedConfig.PostCreateCommands = mergeLifestyleHooks(
		reversed,
		func(entry *ImageMetadata) types.LifecycleHook { return entry.PostCreateCommand },
	)
	mergedConfig.PostStartCommands = mergeLifestyleHooks(
		reversed,
		func(entry *ImageMetadata) types.LifecycleHook { return entry.PostStartCommand },
	)
	mergedConfig.PostAttachCommands = mergeLifestyleHooks(
		reversed,
		func(entry *ImageMetadata) types.LifecycleHook { return entry.PostAttachCommand },
	)
}

func mergeUserFields(mergedConfig *MergedDevContainerConfig, reversed []*ImageMetadata) {
	mergedConfig.WaitFor = firstString(
		reversed,
		func(entry *ImageMetadata) string { return entry.WaitFor },
	)
	mergedConfig.RemoteUser = firstString(
		reversed,
		func(entry *ImageMetadata) string { return entry.RemoteUser },
	)
	mergedConfig.ContainerUser = firstString(
		reversed,
		func(entry *ImageMetadata) string { return entry.ContainerUser },
	)
	mergedConfig.UserEnvProbe = firstString(
		reversed,
		func(entry *ImageMetadata) string { return entry.UserEnvProbe },
	)
}

func mergeEnvironment(
	merged *MergedDevContainerConfig, entries []*ImageMetadata, project *DevContainerConfig,
) {
	merged.RemoteEnv = make(map[string]*string)
	merged.ContainerEnv = make(map[string]string)
	for _, entry := range entries {
		if !entry.Overlay {
			maps.Copy(merged.RemoteEnv, entry.RemoteEnv)
			maps.Copy(merged.ContainerEnv, entry.ContainerEnv)
		}
	}
	maps.Copy(merged.RemoteEnv, project.RemoteEnv)
	maps.Copy(merged.ContainerEnv, project.ContainerEnv)
	for _, entry := range slices.Backward(entries) {
		if entry.Overlay {
			maps.Copy(merged.RemoteEnv, entry.RemoteEnv)
			maps.Copy(merged.ContainerEnv, entry.ContainerEnv)
		}
	}
}

func mergePortsAndShutdownFields(
	mergedConfig *MergedDevContainerConfig,
	reversed []*ImageMetadata,
	copiedConfig *DevContainerConfig,
) {
	mergedConfig.PortsAttributes = mergeMaps(
		reversed,
		func(entry *ImageMetadata) map[string]PortAttribute { return entry.PortsAttributes },
	)
	mergedConfig.OverrideCommand = some(
		reversed,
		func(entry *ImageMetadata) *bool { return entry.OverrideCommand },
	)
	mergedConfig.OtherPortsAttributes = mergeOtherPortsAttributes(reversed)
	mergedConfig.ShutdownAction = firstString(
		reversed,
		func(entry *ImageMetadata) string { return entry.ShutdownAction },
	)
	mergedConfig.ForwardPorts = mergeForwardPorts(reversed)
	mergedConfig.UpdateRemoteUserUID = some(
		reversed,
		func(entry *ImageMetadata) *bool { return entry.UpdateRemoteUserUID },
	)
	mergedConfig.HostRequirements = mergeHostRequirements(reversed)

	if mergedConfig.ShutdownAction == "" {
		mergedConfig.ShutdownAction = defaultShutdownAction(copiedConfig)
	}
}

func collectCustomizations(entries []*ImageMetadata) map[string][]any {
	customizations := map[string][]any{}
	for _, imageMetadata := range entries {
		for k, v := range imageMetadata.Customizations {
			customizations[k] = append(customizations[k], v)
		}
	}
	return customizations
}

func defaultShutdownAction(copiedConfig *DevContainerConfig) string {
	switch {
	case copiedConfig.ShutdownAction != "":
		return copiedConfig.ShutdownAction
	case len(copiedConfig.DockerComposeFile) > 0:
		return ShutdownActionStopCompose
	default:
		return ShutdownActionStopContainer
	}
}

func mergeOtherPortsAttributes(entries []*ImageMetadata) *PortAttribute {
	for _, entry := range entries {
		if entry.OtherPortsAttributes != nil {
			return entry.OtherPortsAttributes
		}
	}
	return nil
}

func mergeMaps[K any](
	entries []*ImageMetadata,
	m func(entry *ImageMetadata) map[string]K,
) map[string]K {
	retMap := map[string]K{}
	for _, entry := range entries {
		entryMap := m(entry)
		maps.Copy(retMap, entryMap)
	}

	return retMap
}

func firstString(entries []*ImageMetadata, m func(entry *ImageMetadata) string) string {
	for _, entry := range entries {
		str := m(entry)
		if str != "" {
			return str
		}
	}
	return ""
}

func mergeHostRequirements(entries []*ImageMetadata) *HostRequirements {
	var merged *HostRequirements
	for _, entry := range entries {
		if entry.HostRequirements == nil {
			continue
		}
		if merged == nil {
			merged = &HostRequirements{}
		}
		if entry.HostRequirements.CPUs > merged.CPUs {
			merged.CPUs = entry.HostRequirements.CPUs
		}
		merged.Memory = maxByteString(merged.Memory, entry.HostRequirements.Memory)
		merged.Storage = maxByteString(merged.Storage, entry.HostRequirements.Storage)
		merged.GPU = mergeGPU(merged.GPU, entry.HostRequirements.GPU)
	}
	return merged
}

var byteSizeMultipliers = map[string]uint64{
	"kb": 1024,
	"mb": 1024 * 1024,
	"gb": 1024 * 1024 * 1024,
	"tb": 1024 * 1024 * 1024 * 1024,
}

func parseByteSize(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	i := 0
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	numStr := s[:i]
	unit := strings.TrimSpace(s[i:])
	unit = strings.Map(unicode.ToLower, unit)

	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0
	}
	if mult, ok := byteSizeMultipliers[unit]; ok {
		return uint64(val * float64(mult))
	}
	return uint64(val)
}

func maxByteString(a, b string) string {
	if parseByteSize(b) > parseByteSize(a) {
		return b
	}
	if a == "" {
		return b
	}
	return a
}

func gpuPriority(g *GPURequirement) int {
	if g == nil {
		return 0
	}
	switch strings.ToLower(g.Value) {
	case gpuFalse:
		return 1
	case gpuOptional:
		return 2
	default:
		return 3
	}
}

func mergeGPU(a, b *GPURequirement) *GPURequirement {
	if gpuPriority(b) > gpuPriority(a) {
		return b
	}
	return a
}

func parsePortRange(port string) (int, int, error) {
	startStr, endStr, _ := strings.Cut(port, "-")

	start, err := strconv.Atoi(startStr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid range start in %q: %w", port, err)
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid range end in %q: %w", port, err)
	}
	if start < 0 || end < 0 {
		return 0, 0, fmt.Errorf("negative port in range %q", port)
	}
	if start > end {
		return 0, 0, fmt.Errorf("invalid port range %q: start (%d) > end (%d)", port, start, end)
	}
	return start, end, nil
}

func expandPortRange(port string) ([]string, error) {
	if strings.Contains(port, ":") {
		return []string{port}, nil
	}

	if !strings.Contains(port, "-") {
		if _, err := strconv.Atoi(port); err != nil {
			return nil, fmt.Errorf("invalid port %q: %w", port, err)
		}
		return []string{port}, nil
	}

	start, end, err := parsePortRange(port)
	if err != nil {
		return nil, err
	}

	ports := make([]string, 0, end-start+1)
	for p := start; p <= end; p++ {
		ports = append(ports, strconv.Itoa(p))
	}
	return ports, nil
}

func mergeForwardPorts(entries []*ImageMetadata) types.StrIntArray {
	seen := map[string]bool{}
	var merged types.StrIntArray
	for _, entry := range entries {
		for _, port := range entry.ForwardPorts {
			merged = appendNewForwardPorts(merged, seen, port)
		}
	}

	return merged
}

func appendNewForwardPorts(
	merged types.StrIntArray,
	seen map[string]bool,
	port string,
) types.StrIntArray {
	expanded, err := expandPortRange(port)
	if err != nil {
		return merged
	}
	for _, p := range expanded {
		key := forwardPortKey(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		merged = append(merged, p)
	}
	return merged
}

// forwardPortKey makes a bare port number and its localhost form count as one port.
func forwardPortKey(port string) string {
	if _, err := strconv.Atoi(port); err == nil {
		return "localhost:" + port
	}
	return port
}

func MergeMounts(entries []*ImageMetadata) []*Mount {
	seen := map[string]bool{}
	var mounts []*Mount
	for _, entry := range entries {
		if entry.Overlay {
			mounts = appendUnseenMounts(mounts, entry.Mounts, seen)
		}
	}
	for _, entry := range slices.Backward(entries) {
		if !entry.Overlay {
			mounts = appendUnseenMounts(mounts, entry.Mounts, seen)
		}
	}
	slices.Reverse(mounts)
	return mounts
}

func appendUnseenMounts(mounts, candidates []*Mount, seen map[string]bool) []*Mount {
	for _, mount := range slices.Backward(candidates) {
		if !seen[mount.Target] {
			mounts = append(mounts, mount)
			seen[mount.Target] = true
		}
	}
	return mounts
}

func mergeLifestyleHooks(
	entries []*ImageMetadata,
	m func(entry *ImageMetadata) types.LifecycleHook,
) []types.LifecycleHook {
	if len(entries) == 0 {
		return nil
	}
	var out []types.LifecycleHook
	for _, entry := range slices.Backward(entries[1:]) {
		val := m(entry)
		if len(val) > 0 {
			out = append(out, val)
		}
	}
	if val := m(entries[0]); len(val) > 0 {
		out = append(out, val)
	}
	return out
}

func collectOrNil[T comparable, K any](entries []K, m func(entry K) T) []T {
	var out []T
	for _, entry := range entries {
		var defaultValue T
		val := m(entry)
		if val != defaultValue {
			out = append(out, m(entry))
		}
	}

	return out
}

func unionOrNil[T any, K any](entries []K, m func(entry K) []T) []T {
	var out []T
	for _, entry := range entries {
		vals := m(entry)
		if len(vals) > 0 {
			out = append(out, vals...)
		}
	}

	return out
}

func unique[T comparable](s []T) []T {
	inResult := make(map[T]bool)
	var result []T
	for _, str := range s {
		if _, ok := inResult[str]; !ok {
			inResult[str] = true
			result = append(result, str)
		}
	}
	return result
}

func some[T any](entries []T, m func(entry T) *bool) *bool {
	for _, entry := range entries {
		boolPtr := m(entry)
		if boolPtr != nil {
			return boolPtr
		}
	}
	return nil
}

func ReverseSlice[T comparable](s []T) []T {
	var r []T
	for _, v := range slices.Backward(s) {
		r = append(r, v)
	}
	return r
}
