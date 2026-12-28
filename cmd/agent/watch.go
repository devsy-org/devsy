package agent

import (
	"context"

	"github.com/devsy-org/devsy/cmd/flags"
)

type Reader struct {
	flags *flags.GlobalFlags
}

func NewReader(globalFlags *flags.GlobalFlags) Reader {
	return Reader{flags: globalFlags}
}

func (r Reader) Tasks(ctx context.Context, workspace string) ([]View, error) {
	c, err := newClient(r.flags)
	if err != nil {
		return nil, err
	}
	states, err := c.list(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return wrap(workspace, states), nil
}
