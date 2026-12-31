package netstat

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	forward8080 = "forward 8080"
	stop8080    = "stop 8080"
)

type mockForwarder struct {
	forwarded     []string
	forwardedAttr []PortForwardAttribute
	stopped       []string
	calls         []string
	forwardErrors map[string]error
	stopErrors    map[string]error
}

func (m *mockForwarder) Forward(port string, attr PortForwardAttribute) error {
	m.calls = append(m.calls, "forward "+port)
	m.forwarded = append(m.forwarded, port)
	m.forwardedAttr = append(m.forwardedAttr, attr)
	return m.forwardErrors[port]
}

func (m *mockForwarder) StopForward(port string) error {
	m.calls = append(m.calls, "stop "+port)
	m.stopped = append(m.stopped, port)
	return m.stopErrors[port]
}

func TestWatcherSkipsFilteredPortsAndForwardsDefault(t *testing.T) {
	mf := &mockForwarder{}
	w := NewWatcher(mf, WithPortFilter(func(port string) bool { return port != "9090" }))
	scan := map[string]listenerIdentity{"8080": {}, "9090": {}}

	require.NoError(t, w.reconcile(scan))
	require.NoError(t, w.reconcile(nil))
	assert.Equal(t, []string{forward8080, stop8080}, mf.calls)
	assert.Equal(t, []PortForwardAttribute{{}}, mf.forwardedAttr)
}

func TestListenPortsInRange_FiltersByRange(t *testing.T) {
	w := NewWatcher(&mockForwarder{})
	socks := []SockTabEntry{
		{LocalAddr: &SockAddr{Port: 80}},
		{LocalAddr: &SockAddr{Port: 1024}},
		{LocalAddr: &SockAddr{Port: 8080}, ino: "71"},
		{LocalAddr: &SockAddr{Port: 12000}},
		{LocalAddr: &SockAddr{Port: 13000}},
		{LocalAddr: nil},
	}

	got := w.listenPortsInRange(socks)

	assert.Equal(t, map[string]listenerIdentity{
		"1024":  {},
		"8080":  {inode: "71"},
		"12000": {},
	}, got)
}

func TestWatcherKeepsSelectedListenerWhenSocketsOverlap(t *testing.T) {
	const port = "8080"
	mf := &mockForwarder{}
	w := NewWatcher(mf, WithPortAttributes(func(_ string, pid int) PortForwardAttribute {
		return PortForwardAttribute{
			ProcessPattern:   "service",
			Label:            "listener",
			RequireLocalPort: pid == 12,
		}
	}))
	addr := &SockAddr{Port: 8080}
	unknown := SockTabEntry{LocalAddr: addr, ino: "10"}
	first := SockTabEntry{LocalAddr: addr, ino: "30", Process: &Process{Pid: 12}}
	second := SockTabEntry{LocalAddr: addr, ino: "40", Process: &Process{Pid: 12}}
	initial := map[string]listenerIdentity{port: {inode: "30", pid: 12}}

	assert.Equal(
		t,
		initial,
		w.listenPortsInRange([]SockTabEntry{first}, []SockTabEntry{second, unknown}),
	)
	scan := w.listenPortsInRange([]SockTabEntry{unknown, second}, []SockTabEntry{first})
	assert.Equal(t, initial, scan)
	require.NoError(t, w.reconcile(scan))

	newcomer := SockTabEntry{LocalAddr: addr, ino: "20", Process: &Process{Pid: 11}}
	require.NoError(
		t,
		w.reconcile(w.listenPortsInRange([]SockTabEntry{newcomer, unknown, first, second})),
	)
	assert.Equal(t, []string{forward8080}, mf.calls)

	require.NoError(t, w.reconcile(w.listenPortsInRange([]SockTabEntry{second, newcomer, unknown})))
	assert.Equal(t, []string{forward8080, stop8080, forward8080}, mf.calls)
	require.Len(t, mf.forwardedAttr, 2)
	assert.True(t, mf.forwardedAttr[0].RequireLocalPort)
	assert.False(t, mf.forwardedAttr[1].RequireLocalPort)
}

func TestWatcherReevaluatesIgnoredAndForwardedListeners(t *testing.T) {
	const port = "8080"
	mf := &mockForwarder{}
	ignored := PortForwardAttribute{OnAutoForward: AutoForwardIgnore, ProcessPattern: "ignored"}
	allowed := PortForwardAttribute{
		OnAutoForward:  AutoForwardSilent,
		Label:          "Web App",
		ProcessPattern: "web",
	}
	policies := map[int]PortForwardAttribute{11: ignored, 12: allowed}
	var resolvedPIDs []int
	w := NewWatcher(mf, WithPortAttributes(func(_ string, pid int) PortForwardAttribute {
		resolvedPIDs = append(resolvedPIDs, pid)
		return policies[pid]
	}))
	scan := map[string]listenerIdentity{port: {inode: "100", pid: 11}}

	require.NoError(t, w.reconcile(scan))
	require.NoError(t, w.reconcile(scan))
	assert.Empty(t, mf.calls)

	scan[port] = listenerIdentity{inode: "100", pid: 12}
	require.NoError(t, w.reconcile(scan))
	assert.Equal(t, []PortForwardAttribute{allowed}, mf.forwardedAttr)

	policies[12] = ignored
	scan[port] = listenerIdentity{inode: "101", pid: 12}
	require.NoError(t, w.reconcile(scan))
	require.NoError(t, w.reconcile(nil))
	assert.Equal(t, []string{forward8080, stop8080}, mf.calls)
	assert.Equal(t, []int{11, 12, 12}, resolvedPIDs)
}

func TestWatcherKeepsForwardWhenNonPatternPolicyIsUnchanged(t *testing.T) {
	const port = "8080"
	mf := &mockForwarder{}
	var resolvedPIDs []int
	w := NewWatcher(mf, WithPortAttributes(func(_ string, pid int) PortForwardAttribute {
		resolvedPIDs = append(resolvedPIDs, pid)
		return PortForwardAttribute{Label: "Number rule", OnAutoForward: "notify"}
	}))

	require.NoError(t, w.reconcile(map[string]listenerIdentity{port: {inode: "100", pid: 12}}))
	scan := w.listenPortsInRange([]SockTabEntry{{LocalAddr: &SockAddr{Port: 8080}, ino: "101"}})
	require.NoError(t, w.reconcile(scan))
	require.NoError(t, w.reconcile(scan))

	assert.Equal(t, []int{12, 0}, resolvedPIDs)
	assert.Equal(t, []string{forward8080}, mf.calls)
}

func TestWatcherRetriesStopBeforeForwardingReplacement(t *testing.T) {
	const port = "8080"
	mf := &mockForwarder{stopErrors: map[string]error{port: assert.AnError}}
	oldPolicy := PortForwardAttribute{ProcessPattern: "old"}
	newPolicy := PortForwardAttribute{ProcessPattern: "new"}
	w := NewWatcher(mf, WithPortAttributes(func(_ string, pid int) PortForwardAttribute {
		if pid == 12 {
			return oldPolicy
		}
		return newPolicy
	}))
	old := listenerIdentity{inode: "100", pid: 12}
	replacement := listenerIdentity{inode: "101", pid: 13}
	scan := map[string]listenerIdentity{port: old}
	require.NoError(t, w.reconcile(scan))

	scan[port] = replacement
	require.ErrorIs(t, w.reconcile(scan), assert.AnError)
	assert.Equal(t, []string{forward8080, stop8080}, mf.calls)

	scan[port] = old
	require.ErrorIs(t, w.reconcile(scan), assert.AnError)
	assert.Equal(t, []string{forward8080, stop8080, stop8080}, mf.calls)

	delete(mf.stopErrors, port)
	scan[port] = replacement
	require.NoError(t, w.reconcile(scan))
	assert.Equal(t, []string{forward8080, stop8080, stop8080, stop8080, forward8080}, mf.calls)
	assert.Equal(t, []PortForwardAttribute{oldPolicy, newPolicy}, mf.forwardedAttr)
}

func TestWatcherReconcilesAndRetriesOnlyFailedTransitions(t *testing.T) {
	mf := &mockForwarder{
		forwardErrors: map[string]error{"9001": assert.AnError},
		stopErrors:    map[string]error{"9002": assert.AnError},
	}
	w := NewWatcher(mf)
	require.NoError(t, w.reconcile(map[string]listenerIdentity{"9000": {}, "9002": {}, "9003": {}}))
	mf.forwarded = nil
	scan := map[string]listenerIdentity{"9000": {}, "9001": {}, "9004": {}}

	err := w.reconcile(scan)
	require.ErrorContains(t, err, "error forwarding port 9001")
	require.ErrorContains(t, err, "error stop forwarding port 9002")
	assert.ElementsMatch(t, []string{"9001", "9004"}, mf.forwarded)
	assert.ElementsMatch(t, []string{"9002", "9003"}, mf.stopped)

	delete(mf.forwardErrors, "9001")
	delete(mf.stopErrors, "9002")
	mf.forwarded, mf.stopped = nil, nil
	require.NoError(t, w.reconcile(scan))
	assert.Equal(t, []string{"9001"}, mf.forwarded)
	assert.Equal(t, []string{"9002"}, mf.stopped)

	mf.forwarded, mf.stopped = nil, nil
	require.NoError(t, w.reconcile(scan))
	assert.Empty(t, mf.forwarded)
	assert.Empty(t, mf.stopped)
}
