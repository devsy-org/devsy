package workspace

import (
	"math"
	"testing"

	clusterv1 "github.com/devsy-org/agentapi/pkg/apis/devsy/cluster/v1"
	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	activityKey          = "sleepmode.devsy.sh/last-activity"
	lastUsedInstanceName = "test-workspace"
	validActivity        = "1700000000"
)

var lastUsedCases = []struct {
	name        string
	annotations map[string]string
	sleepConfig *clusterv1.SleepModeConfig
	want        int64
	warning     bool
}{
	{name: "nil annotations"},
	{name: "empty annotations", annotations: map[string]string{}},
	{
		name:        "valid",
		annotations: map[string]string{activityKey: validActivity},
		want:        1700000000,
	},
	{name: "zero", annotations: map[string]string{activityKey: "0"}},
	{name: "negative", annotations: map[string]string{activityKey: "-5"}, want: -5},
	{
		name:        "maximum",
		annotations: map[string]string{activityKey: "9223372036854775807"},
		want:        math.MaxInt64,
	},
	{name: "invalid", annotations: map[string]string{activityKey: "abc"}, warning: true},
	{name: "empty value", annotations: map[string]string{activityKey: ""}, warning: true},
	{name: "leading space", annotations: map[string]string{activityKey: " 12"}, warning: true},
	{name: "decimal", annotations: map[string]string{activityKey: "12.5"}, warning: true},
	{
		name:        "overflow",
		annotations: map[string]string{activityKey: "9223372036854775808"},
		warning:     true,
	},
	{name: "different key", annotations: map[string]string{"unrelated": validActivity}},
	{
		name:        "sleep config wins",
		annotations: map[string]string{activityKey: validActivity},
		sleepConfig: &clusterv1.SleepModeConfig{
			Status: clusterv1.SleepModeConfigStatus{LastActivity: 1700000100},
		},
		want: 1700000100,
	},
	{
		name:        "zero sleep config wins",
		annotations: map[string]string{activityKey: validActivity},
		sleepConfig: &clusterv1.SleepModeConfig{},
	},
}

func TestPlatformWorkspaceLastUsed(t *testing.T) {
	for _, tt := range lastUsedCases {
		t.Run(tt.name, func(t *testing.T) {
			logs := log.InitTestObserved(t, zapcore.WarnLevel)
			instance := managementv1.DevsyWorkspaceInstance{
				ObjectMeta: metav1.ObjectMeta{
					Name:        lastUsedInstanceName,
					Annotations: tt.annotations,
				},
				Status: managementv1.DevsyWorkspaceInstanceStatus{
					SleepModeConfig: tt.sleepConfig,
				},
			}
			got := platformWorkspaceLastUsed(instance)
			want := types.Unix(tt.want, 0)
			require.True(t, got.Time.Equal(want.Time), "got %v, want %v", got, want)
			requireLastUsedWarning(t, logs, tt.warning)
		})
	}
}

func requireLastUsedWarning(t *testing.T, logs *observer.ObservedLogs, warning bool) {
	t.Helper()
	if !warning {
		require.Equal(t, 0, logs.Len())
		return
	}
	require.Equal(t, 1, logs.Len())
	require.Equal(t, zapcore.WarnLevel, logs.All()[0].Level)
	require.Contains(t, logs.All()[0].Message, activityKey)
	require.Contains(t, logs.All()[0].Message, lastUsedInstanceName)
}
