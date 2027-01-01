package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/sharedfile"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	MinIdleStopTimeout = 3 * DefaultActivityInterval
	idleStopBootGrace  = 5 * time.Minute

	idleStopPolicyName  = "idle-stop.json"
	idleStopWatcherPath = "/tmp/" + config.BinaryName + ".idle-watcher"
)

type IdleStopPolicy struct {
	Timeout string `json:"timeout,omitempty"`
}

type idleStopWatcherRecord struct {
	PID        int    `json:"pid"`
	StartTicks string `json:"startTicks"`
}

type IdleStop struct {
	PolicyPath   string
	ActivityPath string
	WatcherPath  string
	Interval     time.Duration
	MinTimeout   time.Duration
	BootGrace    time.Duration
}

func DefaultIdleStop() IdleStop {
	return IdleStop{
		PolicyPath:   filepath.Join(config.ContainerDataDir, idleStopPolicyName),
		ActivityPath: config.ContainerActivityFile,
		WatcherPath:  idleStopWatcherPath,
		Interval:     time.Second,
		MinTimeout:   MinIdleStopTimeout,
		BootGrace:    idleStopBootGrace,
	}
}

func (s IdleStop) SetPolicy(timeout string) error {
	if timeout == "" {
		err := os.Remove(s.PolicyPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	raw, err := json.Marshal(IdleStopPolicy{Timeout: timeout})
	if err != nil {
		return err
	}
	// #nosec G301 -- the container daemon may run as any user and must read the policy.
	if err := os.MkdirAll(filepath.Dir(s.PolicyPath), 0o755); err != nil {
		return err
	}
	if err := TouchActivity(s.ActivityPath, time.Now()); err != nil {
		return fmt.Errorf("record activity: %w", err)
	}
	return sharedfile.WriteFile(s.PolicyPath, raw, 0o644)
}

func (s IdleStop) Watch(ctx context.Context) error {
	if err := s.announce(); err != nil {
		log.Errorf("inactivity timeout is not available: %v", err)
	}
	started := time.Now()
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	var lastError string
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			expired, err := s.expired(started, now)
			if err != nil && err.Error() != lastError {
				log.Errorf("check inactivity timeout: %v", err)
				lastError = err.Error()
			}
			if expired {
				return ErrInactivityExpired
			}
		}
	}
}

func (s IdleStop) Watching() bool {
	raw, err := sharedfile.ReadFile(s.WatcherPath)
	if err != nil {
		return false
	}
	var record idleStopWatcherRecord
	if err := json.Unmarshal(raw, &record); err != nil || record.PID <= 0 {
		return false
	}
	return sameProcess(record.PID, record.StartTicks)
}

func (s IdleStop) timeout() (time.Duration, error) {
	raw, err := sharedfile.ReadFile(s.PolicyPath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var policy IdleStopPolicy
	if err := json.Unmarshal(raw, &policy); err != nil {
		return 0, err
	}
	timeout, err := time.ParseDuration(policy.Timeout)
	if err != nil || timeout <= 0 {
		return 0, err
	}
	return max(timeout, s.MinTimeout), nil
}

func (s IdleStop) expired(started, now time.Time) (bool, error) {
	timeout, err := s.timeout()
	if err != nil || timeout == 0 {
		return false, err
	}
	last := started
	info, err := os.Stat(s.ActivityPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	case info.ModTime().After(last):
		last = info.ModTime()
	}
	if last.Equal(started) {
		timeout = max(timeout, s.BootGrace)
	}
	return now.Sub(last) >= timeout, nil
}

func (s IdleStop) announce() error {
	if err := sharedfile.EnsureMode(s.ActivityPath, activityFileMode); err != nil {
		return err
	}
	raw, err := json.Marshal(idleStopWatcherRecord{
		PID:        os.Getpid(),
		StartTicks: procStartTicks(os.Getpid()),
	})
	if err != nil {
		return err
	}
	_ = os.Remove(s.WatcherPath)
	return sharedfile.WriteFile(s.WatcherPath, raw, 0o644)
}
