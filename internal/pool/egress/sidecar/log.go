package sidecar

import (
	"context"
	"log/slog"

	"github.com/devsy-org/devsy/internal/pool/egress"
)

const RefusedMessage = "egress refused"

type logDecisions struct{ logger *slog.Logger }

func (l logDecisions) Denied(d egress.Denial) {
	if l.logger != nil {
		l.logger.Info(RefusedMessage,
			"host", d.Host, "port", d.Port, "reason", string(d.Reason))
	}
}

func (l logDecisions) Allowed(egress.Allow) bool { return true }

func (l logDecisions) Healthy() bool { return true }

func (l logDecisions) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func (l logDecisions) Interrupt() {}
