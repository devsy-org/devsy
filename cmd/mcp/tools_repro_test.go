package mcp

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	reprocmd "github.com/devsy-org/devsy/cmd/repro"
	"github.com/devsy-org/devsy/internal/repro"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReproduceTrustNeedsThePersonsPermission(t *testing.T) {
	for name, tc := range map[string]struct {
		allowed, requested, wantRun, wantTrust bool
	}{
		"not asked":             {wantRun: true},
		"asked, not allowed":    {requested: true},
		"allowed, not asked":    {allowed: true, wantRun: true},
		"allowed and requested": {allowed: true, requested: true, wantRun: true, wantTrust: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := &ServeCmd{GlobalFlags: &flags.GlobalFlags{}, AllowTrustRepository: tc.allowed}
			ran, trusted := false, false

			_, err := cmd.reproduce(
				t.Context(),
				reproInput{TrustRepository: tc.requested},
				func(_ context.Context, options reprocmd.Options) (repro.Record, error) {
					ran, trusted = true, options.TrustRepository
					return repro.Record{}, nil
				},
			)

			assert.Equal(t, tc.wantRun, ran)
			assert.Equal(t, tc.wantTrust, trusted)
			if tc.wantRun {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errTrustNotAllowed)
			}
		})
	}
}
