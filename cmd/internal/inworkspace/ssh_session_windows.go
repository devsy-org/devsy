//go:build windows

package inworkspace

import (
	"errors"
	"os"
	"time"
)

func spawnSessionHost() error {
	return errors.New("sessions that survive a lost connection are not supported on Windows")
}

func verifyPrivateDir(_ string) error { return nil }

type sessionFiles struct{}

func claimSession(_ string) (*sessionFiles, error) { return &sessionFiles{}, nil }

func (f *sessionFiles) noteWaiting(_ time.Duration) {}

func (f *sessionFiles) release() {}

func sweepSessions(_ string, _ int) {}

func notifyEviction(chan<- os.Signal) {}

func hangUpSessionProcesses() {}
