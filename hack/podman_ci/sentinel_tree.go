package main

import "time"

// procIdentity is what an open process handle reports about its process.
type procIdentity struct {
	Start  time.Time
	Parent int
}

// snapProc is one row of a process snapshot.
type snapProc struct {
	PID       int
	ParentPID int
	Name      string
}

// collectDescendants returns root and every process below it, parents first.
// identify reads a process through an open handle. A child counts only when
// its handle reports the parent id the snapshot gave it and a start no earlier
// than its parent, so an id that Windows reused between the snapshot and the
// open never pulls an unrelated process in. Unreadable processes are left out.
func collectDescendants(
	root int,
	snapshot []snapProc,
	identify func(pid int) (procIdentity, bool),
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
		parentID, ok := identify(parent)
		if !ok {
			continue
		}
		for _, child := range children[parent] {
			if seen[child.PID] || !belongsTo(child, parentID.Start, identify) {
				continue
			}
			seen[child.PID] = true
			found = append(found, procEntry{PID: child.PID, Name: child.Name})
		}
	}
	return found
}

// belongsTo reports whether child is a real descendant: not a system process,
// still owned by the parent the snapshot named, and not started before it.
func belongsTo(
	child snapProc,
	parentStart time.Time,
	identify func(pid int) (procIdentity, bool),
) bool {
	if child.PID < lowestUserPID {
		return false
	}
	id, known := identify(child.PID)
	return known && id.Parent == child.ParentPID && !id.Start.Before(parentStart)
}
