package kubernetes

import "time"

type intervalTimer struct {
	nextMessage  time.Time
	tickInterval time.Duration
}

func newIntervalTimer(tickInterval time.Duration) *intervalTimer {
	return &intervalTimer{
		nextMessage:  time.Now().Add(tickInterval),
		tickInterval: tickInterval,
	}
}

func (t *intervalTimer) Tick(now time.Time) {
	t.nextMessage = now.Add(t.tickInterval)
}

func (t *intervalTimer) IntervalPassed(now time.Time) bool {
	return now.After(t.nextMessage)
}
