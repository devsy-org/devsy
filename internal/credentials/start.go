package credentials

import (
	"context"
	"fmt"
	"net"
	"strconv"

	portpkg "github.com/devsy-org/devsy/internal/port"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/random"
)

func StartCredentialsServer(
	ctx context.Context,
	client CredentialsClient,
) (int, error) {
	port, err := portpkg.FindAvailablePort(random.InRange(13000, 17000))
	if err != nil {
		return 0, err
	}

	ln, err := (&net.ListenConfig{}).Listen(
		ctx,
		"tcp",
		net.JoinHostPort("localhost", strconv.Itoa(port)),
	)
	if err != nil {
		return 0, fmt.Errorf("listen on port %d: %w", port, err)
	}

	go func() {
		if err := RunCredentialsServerWithListener(ctx, ln, client, ""); err != nil {
			log.Errorf("error running git credentials server: error=%v", err)
		}
	}()

	return port, nil
}
