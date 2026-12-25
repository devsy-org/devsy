package kubernetes

import (
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	gpuResourceName   = corev1.ResourceName("nvidia.com/gpu")
	gpuResourceSuffix = "/gpu"
)

func (k *KubernetesDriver) SchedulesHostRequirements() {}

func applySecurityOpt(
	securityContext *corev1.SecurityContext,
	securityOpt []string,
	allowsNoNewPrivileges bool,
) {
	for _, opt := range securityOpt {
		key, value := splitSecurityOpt(opt)
		applied := false
		switch key {
		case "seccomp", "apparmor":
			applied = setUnconfinedProfile(securityContext, key, value)
		case "label":
			applied = setSELinuxOption(securityContext, value)
		case "no-new-privileges":
			applied = allowsNoNewPrivileges && forbidNewPrivileges(securityContext, value)
		}
		if !applied {
			log.Warnf("securityOpt %q is not supported on Kubernetes, ignoring it", opt)
		}
	}
}

func splitSecurityOpt(opt string) (key, value string) {
	index := strings.IndexAny(opt, "=:")
	if index < 0 {
		return opt, ""
	}

	return opt[:index], opt[index+1:]
}

func setUnconfinedProfile(securityContext *corev1.SecurityContext, key, value string) bool {
	if value != "unconfined" {
		return false
	}
	if key == "seccomp" {
		securityContext.SeccompProfile = &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeUnconfined,
		}
		return true
	}
	securityContext.AppArmorProfile = &corev1.AppArmorProfile{
		Type: corev1.AppArmorProfileTypeUnconfined,
	}

	return true
}

func forbidNewPrivileges(securityContext *corev1.SecurityContext, value string) bool {
	if value == "false" {
		return false
	}
	securityContext.AllowPrivilegeEscalation = new(bool)

	return true
}

func setSELinuxOption(securityContext *corev1.SecurityContext, label string) bool {
	key, value, found := strings.Cut(label, ":")
	if !found || !slices.Contains([]string{"user", "role", "type", "level"}, key) {
		return false
	}
	if securityContext.SELinuxOptions == nil {
		securityContext.SELinuxOptions = &corev1.SELinuxOptions{}
	}

	options := securityContext.SELinuxOptions
	switch key {
	case "user":
		options.User = value
	case "role":
		options.Role = value
	case "type":
		options.Type = value
	default:
		options.Level = value
	}

	return true
}

func applyHostRequirements(
	resources corev1.ResourceRequirements,
	requirements *config.HostRequirements,
) corev1.ResourceRequirements {
	if requirements == nil {
		return resources
	}

	result := *resources.DeepCopy()
	if requirements.CPUs > 0 {
		requestAtLeast(
			&result,
			corev1.ResourceCPU,
			*resource.NewQuantity(int64(requirements.CPUs), resource.DecimalSI),
		)
	}
	if memory, ok := requiredBytes("memory", requirements.Memory); ok {
		requestAtLeast(&result, corev1.ResourceMemory, memory)
	}
	requestGPU(&result, requirements)

	return result
}

func requestAtLeast(
	resources *corev1.ResourceRequirements,
	name corev1.ResourceName,
	required resource.Quantity,
) {
	configured, found := resources.Requests[name]
	if !found {
		limit, limited := resources.Limits[name]
		if !limited || limit.Cmp(required) >= 0 {
			if resources.Requests == nil {
				resources.Requests = corev1.ResourceList{}
			}
			resources.Requests[name] = required
			return
		}
		configured = limit
	}

	if configured.Cmp(required) < 0 {
		log.Warnf(
			"hostRequirements asks for %s of %s, keeping the configured %s",
			required.String(), name, configured.String(),
		)
	}
}

func requestGPU(resources *corev1.ResourceRequirements, requirements *config.HostRequirements) {
	if requirements.GPU == nil {
		return
	}
	required, err := strconv.ParseBool(requirements.GPU.Value)
	if err != nil || !required || hasGPU(resources.Requests) || hasGPU(resources.Limits) {
		return
	}

	if resources.Limits == nil {
		resources.Limits = corev1.ResourceList{}
	}
	resources.Limits[gpuResourceName] = *resource.NewQuantity(1, resource.DecimalSI)
}

func hasGPU(list corev1.ResourceList) bool {
	for name := range list {
		if strings.HasSuffix(string(name), gpuResourceSuffix) {
			return true
		}
	}

	return false
}

func requiredBytes(field, size string) (resource.Quantity, bool) {
	if size == "" {
		return resource.Quantity{}, false
	}
	value, err := config.ParseSizeToBytes(size)
	if err != nil || value > uint64(1<<62) {
		log.Warnf("hostRequirements %s %q is not a usable size, ignoring it", field, size)
		return resource.Quantity{}, false
	}

	return *resource.NewQuantity(int64(value), resource.BinarySI), true
}

func requiredStorage(options *driver.RunOptions) (resource.Quantity, bool) {
	if options == nil || options.HostRequirements == nil {
		return resource.Quantity{}, false
	}

	return requiredBytes("storage", options.HostRequirements.Storage)
}
