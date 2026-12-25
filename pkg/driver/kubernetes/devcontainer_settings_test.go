package kubernetes

import (
	"context"
	"strconv"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestSecurityOptReachesTheSecurityContext(t *testing.T) {
	securityContext, err := securityContextOptions{SecurityOpt: []string{
		"seccomp=unconfined",
		"apparmor:unconfined",
		"label=type:container_t",
		"no-new-privileges",
		"seccomp=/tmp/profile.json",
	}}.resolve()
	require.NoError(t, err)

	assert.Equal(t, corev1.SeccompProfileTypeUnconfined, securityContext.SeccompProfile.Type)
	assert.Equal(t, corev1.AppArmorProfileTypeUnconfined, securityContext.AppArmorProfile.Type)
	assert.Equal(t, "container_t", securityContext.SELinuxOptions.Type)
	assert.False(t, *securityContext.AllowPrivilegeEscalation)
}

func TestSecurityOptIsDroppedByStrictSecurity(t *testing.T) {
	securityContext, err := securityContextOptions{
		StrictSecurity: strconv.FormatBool(true),
		SecurityOpt:    []string{"seccomp=unconfined"},
	}.resolve()
	require.NoError(t, err)

	assert.Nil(t, securityContext.SeccompProfile)
}

func TestHostRequirementsBecomeResourceRequests(t *testing.T) {
	resources := applyHostRequirements(corev1.ResourceRequirements{}, &config.HostRequirements{
		CPUs:   2,
		Memory: "4gb",
		GPU:    &config.GPURequirement{Value: strconv.FormatBool(true)},
	})

	assert.Equal(t, "2", resources.Requests.Cpu().String())
	assert.Equal(t, "4Gi", resources.Requests.Memory().String())
	gpu := resources.Limits[gpuResourceName]
	assert.Equal(t, "1", gpu.String())
}

func TestConfiguredResourcesTakePrecedence(t *testing.T) {
	configured := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory:              resource.MustParse("1Gi"),
			corev1.ResourceName("amd.com/gpu"): resource.MustParse("1"),
		},
	}

	resources := applyHostRequirements(configured, &config.HostRequirements{
		CPUs:   8,
		Memory: "16gb",
		GPU:    &config.GPURequirement{Value: strconv.FormatBool(true)},
	})

	assert.Equal(t, configured, resources)
}

func TestOptionalGPUIsNotRequested(t *testing.T) {
	resources := applyHostRequirements(corev1.ResourceRequirements{}, &config.HostRequirements{
		GPU: &config.GPURequirement{Value: "optional"},
	})

	assert.Empty(t, resources.Limits)
}

func TestRequiredStorage(t *testing.T) {
	storage, ok := requiredStorage(&driver.RunOptions{
		HostRequirements: &config.HostRequirements{Storage: "32gb"},
	})

	require.True(t, ok)
	assert.Equal(t, "32Gi", storage.String())
}

func TestTimeoutSaysWhyThePodWasNotScheduled(t *testing.T) {
	pod := &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
		Type:    corev1.PodScheduled,
		Status:  corev1.ConditionFalse,
		Message: "0/1 nodes are available: 1 Insufficient cpu.",
	}}}}

	err := withSchedulingReason(context.DeadlineExceeded, pod)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "Insufficient cpu")
	require.NoError(t, withSchedulingReason(nil, pod))
}
