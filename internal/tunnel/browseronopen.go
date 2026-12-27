package tunnel

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/open"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

var openURLFunc = open.Open

func (f *forwarder) maybeOpenBrowser(ctx context.Context, port string, attr config2.PortAttribute) {
	if !attr.IsOpenBrowserAction() {
		return
	}
	if attr.IsOpenOnceAction() {
		if f.openedOnce == nil {
			f.openedOnce = map[string]bool{}
		}
		if f.openedOnce[port] {
			return
		}
		f.openedOnce[port] = true
	}

	go openPortInBrowser(ctx, port, attr)
}

func openPortInBrowser(ctx context.Context, port string, attr config2.PortAttribute) {
	scheme := "http"
	if attr.Protocol == config2.ProtocolHTTPS {
		scheme = "https"
	}
	url := fmt.Sprintf("%s://localhost:%s", scheme, port)
	if err := openURLFunc(ctx, url); err != nil {
		log.Warnf("could not open browser for forwarded port %s: %v", port, err)
	}
}
