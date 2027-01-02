package workspaceaddress

import (
	"testing"

	"github.com/devsy-org/devsy/internal/desktop"
	"github.com/devsy-org/devsy/internal/types"
	devcontainer "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	database = "db:5432"
	onlyApp  = "localhost:3000"
	ignore   = "ignore"
	webLabel = "Web"
)

func mergedPorts(
	forwarded []string,
	attributes map[string]devcontainer.PortAttribute,
) PortConfig {
	merged := &devcontainer.MergedDevContainerConfig{}
	merged.ForwardPorts = types.StrIntArray(forwarded)
	merged.PortsAttributes = attributes
	return NewPortConfig(merged)
}

func ignoringOtherPorts(attributes map[string]devcontainer.PortAttribute) PortConfig {
	merged := &devcontainer.MergedDevContainerConfig{}
	merged.PortsAttributes = attributes
	merged.OtherPortsAttributes = &devcontainer.PortAttribute{OnAutoForward: ignore}
	return NewPortConfig(merged)
}

func TestHostsSharingAPortAndLabelResolveTheSameWayEveryTime(t *testing.T) {
	attributes := map[string]devcontainer.PortAttribute{
		"app:3000":   {Label: webLabel},
		"admin:3000": {Label: webLabel},
	}
	for range 100 {
		target, found := mergedPorts(nil, attributes).Named("web")
		assert.True(t, found)
		assert.Equal(t, "admin:3000", target.Address())
	}
}

func TestFirstForwardPortIsTheDefault(t *testing.T) {
	target, found := mergedPorts([]string{database, "3000"}, nil).Declared()
	assert.True(t, found)
	assert.Equal(t, database, target.Address())
}

func TestDetectedDefault(t *testing.T) {
	labelled := map[string]devcontainer.PortAttribute{"5173": {Label: "Web App"}}
	ignored := map[string]devcontainer.PortAttribute{"9229": {OnAutoForward: ignore}}
	mutedLabel := map[string]devcontainer.PortAttribute{
		"5173": {Label: webLabel, OnAutoForward: ignore},
	}
	ranged := map[string]devcontainer.PortAttribute{"3000-3010": {Label: webLabel}}
	for name, test := range map[string]struct {
		ports     PortConfig
		listening []int
		want      string
	}{
		"only port":            {mergedPorts(nil, nil), []int{3000}, onlyApp},
		"IDE port ignored":     {mergedPorts(nil, nil), []int{3000, 10800}, onlyApp},
		"ignored port skipped": {mergedPorts(nil, ignored), []int{3000, 9229}, onlyApp},
		"labelled port wins":   {mergedPorts(nil, labelled), []int{3000, 5173}, "localhost:5173"},
		"ignored label loses":  {mergedPorts(nil, mutedLabel), []int{3000, 5173}, onlyApp},
		"several unlabelled":   {mergedPorts(nil, nil), []int{3000, 4000}, ""},
		"labelled range wins":  {mergedPorts(nil, ranged), []int{3000, 4000}, onlyApp},
		"other ports ignored": {
			ignoringOtherPorts(map[string]devcontainer.PortAttribute{"4000": {}}),
			[]int{3000, 4000},
			"localhost:4000",
		},
		"nothing listening": {mergedPorts(nil, nil), nil, ""},
	} {
		target, found := test.ports.Detected(test.listening)
		assert.Equal(t, test.want != "", found, name)
		if found {
			assert.Equal(t, test.want, target.Address(), name)
		}
	}
}

func TestNamedPorts(t *testing.T) {
	ports := mergedPorts(
		[]string{database},
		map[string]devcontainer.PortAttribute{"5173": {Label: "Web App"}},
	)
	for selector, want := range map[string]string{
		"8080": "localhost:8080", "web-app": "localhost:5173", "db": database,
	} {
		target, found := ports.Named(selector)
		assert.True(t, found, selector)
		assert.Equal(t, want, target.Address(), selector)
	}
	for _, selector := range []string{"", "nope", "0", "70000"} {
		_, found := ports.Named(selector)
		assert.False(t, found, selector)
	}
}

func TestNumericAndRepeatedLabelsAreNotNames(t *testing.T) {
	ports := mergedPorts(nil, map[string]devcontainer.PortAttribute{
		"5173": {Label: "8080"},
		"3000": {Label: "web"},
		"4000": {Label: webLabel},
	})
	address := Describe(
		Record{Name: testWorkspace}, RunningRouter{Port: DefaultPort, Scheme: schemeHTTP}, ports,
	)
	web := NamedPort{Name: "web", URL: "http://web.api.localhost:15080"}
	assert.Equal(t, []NamedPort{web}, address.Ports)
	target, found := ports.Named("8080")
	assert.True(t, found)
	assert.Equal(t, "localhost:8080", target.Address())
}

func TestLocalhostAttributeWinsOverOtherPorts(t *testing.T) {
	ports := NewPortConfig(&devcontainer.MergedDevContainerConfig{
		PortsAttributes: map[string]devcontainer.PortAttribute{
			onlyApp: {Label: webLabel},
		},
		OtherPortsAttributes: &devcontainer.PortAttribute{OnAutoForward: ignore},
	})
	target, ok := ports.Detected([]int{3000, 4000})
	require.True(t, ok)
	assert.Equal(t, Target{Host: localhost, Port: 3000}, target)
}

func TestDesktopNameReachesTheVirtualDesktopPort(t *testing.T) {
	target, ok := NewPortConfig(nil).Named("desktop")
	assert.True(t, ok)
	assert.Equal(t, Target{Host: "localhost", Port: desktop.Port}, target)
}
