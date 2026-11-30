package main

import "time"

// snapProc is one row of a process snapshot.
type snapProc struct {
	PID       int
	ParentPID int
	Name      string
}

// collectDescendants returns root and every process below it, parents first.
// A child counts only when it started no earlier than its parent, so a parent
// id that Windows reused for an unrelated process never pulls that process
// in. Processes whose start time cannot be read are left out.
func collectDescendants(
	root int,
	snapshot []snapProc,
	started func(pid int) (time.Time, bool),
) []procEntry {
	children := map[int][]snapProc{}
	names := map[int]string{}
	for _, p := range snapshot {
		children[p.ParentPID] = append(children[p.ParentPID], p)
		names[p.PID] = p.Name
	}
	found := []procEntry{{PID: root, Name: names[root]}}
	seen := map[int]bool{root: true}
	for next := 0; next < len(found); next++ {
		parent := found[next].PID
		parentStart, ok := started(parent)
		if !ok {
			continue
		}
		for _, child := range children[parent] {
			if seen[child.PID] || !belongsTo(child, parentStart, started) {
				continue
			}
			seen[child.PID] = true
			found = append(found, procEntry{PID: child.PID, Name: child.Name})
		}
	}
	return found
}

// belongsTo reports whether child is a real descendant: not a system process
// and not started before its parent, which would mean the parent id was reused.
func belongsTo(
	child snapProc,
	parentStart time.Time,
	started func(pid int) (time.Time, bool),
) bool {
	if child.PID < lowestUserPID {
		return false
	}
	childStart, known := started(child.PID)
	return known && !childStart.Before(parentStart)
}
