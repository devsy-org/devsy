package devcontainer

import (
	"context"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

func runReportedPhase(
	ctx context.Context,
	reporter status.Reporter,
	phase status.Phase,
	run func(context.Context) (*config.Result, error),
) (*config.Result, error) {
	var result *config.Result
	var runErr error
	reportedErr := status.Run(
		ctx,
		reporter,
		status.Operation{Phase: phase},
		func(ctx context.Context) error {
			result, runErr = run(ctx)
			if runErr != nil {
				return runErr
			}
			return result.Err()
		},
	)
	if reportedErr != nil {
		log.Debugf("%s failed: %v", phase, reportedErr)
	}
	return result, runErr
}
