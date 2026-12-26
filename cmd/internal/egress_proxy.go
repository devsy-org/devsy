package cmdinternal

import (
	"github.com/devsy-org/devsy/cmd/egressproxy"
	"github.com/spf13/cobra"
)

func NewEgressProxyCmd() *cobra.Command { return egressproxy.NewCommand() }
