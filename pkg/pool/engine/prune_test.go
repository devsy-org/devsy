//go:build !windows

package engine

import (
	"errors"
	"time"
)

type countingPruner struct {
	Store
	calls int
	err   error
}

func (p *countingPruner) PruneKeys() (int, error) {
	p.calls++
	return 0, p.err
}

func (s *EngineSuite) TestSweepRemovesOldRecordsAtMostOnceAnHour() {
	f := s.setupRun()
	pruner := &countingPruner{Store: f.eng.store, err: errors.New("disk full")}
	f.eng.store = pruner
	for _, step := range []struct {
		wait time.Duration
		want int
	}{
		{0, 1}, {time.Minute, 1}, {pruneInterval, 2}, {pruneInterval - time.Second, 2},
	} {
		s.now = s.now.Add(step.wait)
		_, err := f.eng.Sweep(s.T().Context())
		s.Require().NoError(err)
		s.Equal(step.want, pruner.calls)
	}
}
