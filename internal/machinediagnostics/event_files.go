package machinediagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func readEvents(
	dir string,
) ([]Event, error) {
	paths, err := diagnosticEventPaths(dir)
	if err != nil {
		return nil, err
	}
	var events []Event
	for _, p := range paths {
		fileEvents, err := readDiagnosticEventFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		events = append(events, fileEvents...)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Sequence < events[j].Sequence })
	return events, nil
}

func diagnosticEventPaths(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".ndjson") {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func readDiagnosticEventFile(path string) ([]Event, error) {
	content, err := os.ReadFile(path) //nolint:gosec // paths come from the diagnostics directory.
	if err != nil {
		return nil, err
	}
	var events []Event
	lines := bytes.Split(content, []byte{'\n'})
	for index, line := range lines {
		if len(line) == 0 {
			continue
		}
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			if index == len(lines)-1 && !bytes.HasSuffix(content, []byte{'\n'}) {
				break
			}
			return nil, fmt.Errorf("decode diagnostic event %s record %d: %w", path, index+1, err)
		}
		events = append(events, event)
	}
	return events, nil
}

func freshness(status *Status, interval time.Duration, now time.Time) Freshness {
	if status == nil || status.UpdatedAt.IsZero() {
		return FreshnessUnknown
	}
	if parsed, err := time.ParseDuration(status.PatrolInterval); err == nil && parsed > 0 {
		interval = parsed
	}
	threshold := 3 * interval
	threshold = max(threshold, 90*time.Second)
	if now.Sub(status.UpdatedAt) > threshold {
		return FreshnessStale
	}
	return FreshnessFresh
}
