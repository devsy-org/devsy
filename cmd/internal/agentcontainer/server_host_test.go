package agentcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/ide"
	"github.com/devsy-org/devsy/pkg/config"
)

func TestServerHostStaysOnAllInterfacesUnlessLoopbackIsAsked(t *testing.T) {
	cases := map[string]string{
		"":                 ide.AllInterfacesHost,
		ide.LoopbackHost:   ide.LoopbackHost,
		"127.0.0.1'; id #": ide.AllInterfacesHost,
	}
	for value, want := range cases {
		got := serverHost(map[string]config.OptionValue{ide.ServerHostOption: {Value: value}})
		if got != want {
			t.Errorf("serverHost(%q) = %q, want %q", value, got, want)
		}
	}
}
