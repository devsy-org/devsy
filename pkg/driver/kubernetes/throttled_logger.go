package kubernetes

import (
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

// rateLimitedLogger is a logger that throttles the output,
// i.e. it only logs a message if a certain amount of time has passed since the last log message.
type rateLimitedLogger struct {
	timer *intervalTimer
}

func newRateLimitedLogger(throttlingInterval time.Duration) *rateLimitedLogger {
	return &rateLimitedLogger{
		timer: newIntervalTimer(throttlingInterval),
	}
}

func (t *rateLimitedLogger) Infof(format string, args ...any) {
	t.logf(log.Infof, format, args...)
}

func (t *rateLimitedLogger) Debugf(format string, args ...any) {
	t.logf(log.Debugf, format, args...)
}

type loggingFunc func(string, ...any)

func (t *rateLimitedLogger) logf(fn loggingFunc, format string, args ...any) {
	now := time.Now()
	if t.timer.IntervalPassed(now) {
		fn(format, args...)
		t.timer.Tick(now)
	}
}
