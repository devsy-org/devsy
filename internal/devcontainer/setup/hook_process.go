package setup

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

const (
	processMarkerSuffix  = ".pid"
	leftoverPollInterval = 200 * time.Millisecond
)

type processTracker struct {
	name    string
	enabled bool
	path    string
}

func newProcessTracker(markerName string, enabled bool) *processTracker {
	return &processTracker{name: markerName, enabled: enabled}
}

func (t *processTracker) started(pid int) {
	dir := containerDataDir()
	identity := processIdentity(pid)
	if !t.enabled || dir == "" || identity == "" {
		return
	}
	t.path = filepath.Join(dir, t.name+"."+strconv.Itoa(pid)+processMarkerSuffix)
	if err := os.WriteFile(t.path, []byte(identity), 0o600); err != nil {
		log.Debugf("record hook process: %v", err)
	}
}

func (t *processTracker) done() {
	if t.path == "" {
		return
	}
	if err := os.Remove(t.path); err != nil && !os.IsNotExist(err) {
		log.Debugf("remove hook process record: %v", err)
	}
}

func processIdentity(pid int) string {
	// #nosec G304 -- path is built from a process id
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	_, after, found := strings.Cut(string(data), ") ")
	fields := strings.Fields(after)
	const startTimeField = 19
	if !found || len(fields) <= startTimeField || fields[0] == "Z" {
		return ""
	}
	return fields[startTimeField]
}

func stillRunning(path, markerName string) bool {
	suffix := strings.TrimPrefix(filepath.Base(path), markerName+".")
	pid, err := strconv.Atoi(strings.TrimSuffix(suffix, processMarkerSuffix))
	if err != nil {
		return false
	}
	// #nosec G304 -- path comes from the container data directory
	recorded, err := os.ReadFile(path)
	return err == nil && string(recorded) == processIdentity(pid)
}

func waitForLeftover(ctx context.Context, dir, markerName string) error {
	paths, err := filepath.Glob(filepath.Join(dir, markerName+".*"+processMarkerSuffix))
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := waitForProcess(ctx, path, markerName); err != nil {
			return err
		}
	}
	return nil
}

func waitForProcess(ctx context.Context, path, markerName string) error {
	if stillRunning(path, markerName) {
		log.Warnf("%s is still running from an earlier start; waiting for it", markerName)
	}
	for stillRunning(path, markerName) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(leftoverPollInterval):
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Debugf("remove hook process record: %v", err)
	}
	return nil
}
