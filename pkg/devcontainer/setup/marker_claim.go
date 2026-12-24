package setup

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/devsy-org/devsy/pkg/log"
	"github.com/gofrs/flock"
)

const failedMarkerSuffix = ".failed"

func claimMarker(
	ctx context.Context,
	markerName, markerContent string,
) (release func(), claimed bool, err error) {
	if markerContent == "" {
		return func() {}, true, nil
	}

	dir := containerDataDir()
	release, err = lockMarker(ctx, dir, markerName)
	if err != nil {
		return func() {}, false, err
	}

	claimed, err = prepareRun(ctx, dir, markerName, markerContent)
	if !claimed {
		release()
		return func() {}, false, err
	}
	return release, true, nil
}

func lockMarker(ctx context.Context, dir, markerName string) (release func(), err error) {
	if dir == "" || securedContainerDataDir(dir) == "" {
		return nil, fmt.Errorf("container data directory is unavailable")
	}
	lock := flock.New(filepath.Join(dir, markerName+".lock"), flock.SetPermissions(0o600))
	locked, err := lock.TryLock()
	if err == nil && !locked {
		log.Warnf("%s is still running from an earlier start; waiting for it", markerName)
		_, err = lock.TryLockContext(ctx, leftoverPollInterval)
	}
	if err != nil {
		return nil, fmt.Errorf("lock marker %s: %w", markerName, err)
	}
	return func() {
		if err := lock.Unlock(); err != nil {
			log.Debugf("unlock marker %s: %v", markerName, err)
		}
	}, nil
}

func prepareRun(ctx context.Context, dir, markerName, markerContent string) (bool, error) {
	done, err := markerExists(markerName, markerContent)
	if err != nil || done {
		return false, err
	}
	if err := waitForLeftover(ctx, dir, markerName); err != nil {
		return false, err
	}
	return true, nil
}

func finishMarker(markerName, markerContent string, runErr error) error {
	if markerContent == "" {
		return runErr
	}
	if runErr != nil {
		if err := writeMarker(markerName+failedMarkerSuffix, markerContent); err != nil {
			log.Debugf("record failure of %s: %v", markerName, err)
		}
		return runErr
	}
	return writeMarker(markerName, markerContent)
}

func failedEarlier(markerName, markerContent string) bool {
	if markerContent == "" {
		return false
	}
	failed, err := markerExists(markerName+failedMarkerSuffix, markerContent)
	if err != nil || !failed {
		return false
	}
	done, err := markerExists(markerName, markerContent)
	return err == nil && !done
}

func (d DeferredHooks) Pending() []string {
	var phases []string
	for _, ph := range d.hooks {
		if len(ph.params.commands) == 0 {
			continue
		}
		done, err := markerExists(ph.params.name, ph.params.content)
		if ph.params.content == "" || err != nil || !done {
			phases = append(phases, string(ph.phase))
		}
	}
	return phases
}

func (d DeferredHooks) FailedEarlier() []string {
	var phases []string
	for _, ph := range d.hooks {
		if len(ph.params.commands) > 0 && failedEarlier(ph.params.name, ph.params.content) {
			phases = append(phases, string(ph.phase))
		}
	}
	return phases
}
