package workspace

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

const (
	instanceIDLabel          = "devsy.sh/workspace-id"
	instanceUIDLabel         = "devsy.sh/workspace-uid"
	instanceSourceAnnotation = "devsy.sh/workspace-source"
)

type proxyInstance struct {
	metav1.ObjectMeta `json:"metadata"`
	Spec              proxyInstanceSpec   `json:"spec"`
	Status            proxyInstanceStatus `json:"status"`
}

type proxyInstanceSpec struct {
	DisplayName string `json:"displayName,omitempty"`
}

type proxyInstanceStatus struct {
	SleepModeConfig *proxySleepModeConfig `json:"sleepModeConfig,omitempty"`
}

type proxySleepModeConfig struct {
	Status proxySleepModeStatus `json:"status"`
}

type proxySleepModeStatus struct {
	LastActivity int64 `json:"lastActivity,omitempty"`
}
