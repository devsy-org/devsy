//go:build linux || darwin

package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

const missingName = "missing"

func TestQueriesDoNotOpenPromptFile(t *testing.T) {
	f := newFixture(t)
	id := f.busyRecord(t)
	stop, done := f.start(t, 0)
	defer stop()
	for _, tc := range []struct{ op, frame string }{
		{"ping", "pong"}, {opStatus, opStatus}, {opList, opList},
	} {
		raw, err := json.Marshal(request{
			V: 1, Op: tc.op, Session: id, PromptFile: filepath.Join(t.TempDir(), missingName),
		})
		require.NoError(t, err)
		require.Equal(t, tc.frame, socketQuery(t, f, string(raw)).Type)
	}
	stop()
	require.NoError(t, receive(t, done))
}

func TestListKeepsActiveAndNewestSessions(t *testing.T) {
	now := time.Now()
	records := []session.Session{
		{ID: "older-active", State: session.StateBusy, Created: now.Add(-time.Hour)},
		{ID: "newer-active", State: session.StateQueued, Created: now},
	}
	for i := range maxListRecords + 2 {
		records = append(records, session.Session{
			ID: fmt.Sprint(i), Created: now.Add(time.Duration(i) * time.Second),
			State: session.StateDeleted,
		})
	}
	got := listFrame(records)
	require.True(t, got.Truncated)
	require.Len(t, got.Sessions, maxListRecords)
	require.Equal(t, "newer-active", got.Sessions[0].ID)
	require.Equal(t, "older-active", got.Sessions[1].ID)
	require.Equal(t, fmt.Sprint(maxListRecords+1), got.Sessions[2].ID)
	require.Equal(t, "4", got.Sessions[maxListRecords-1].ID)
}

func TestSocketQueries(t *testing.T) {
	f := newFixture(t)
	id := f.busyRecord(t)
	stop, result := f.start(t, 0)
	defer stop()
	for _, tc := range []struct{ request, want string }{
		{pingJSON, "pong"},
		{`{"v":1,"op":"list"}`, opList},
		{fmt.Sprintf(`{"v":1,"op":"status","session":%q}`, id), opStatus},
		{`{"v":1,"op":"status","request_id":"missing"}`, "error"},
		{`{"v":1,"op":"unregistered"}`, frameError},
	} {
		got := socketQuery(t, f, tc.request)
		require.Equal(t, tc.want, got.Type)
		if got.Type == opStatus {
			require.Equal(t, id, got.Record.ID)
		}
	}
	stop()
	require.NoError(t, receive(t, result))
}

func socketQuery(t *testing.T, f fixture, request string) frame {
	t.Helper()
	conn := f.connect(t)
	require.NoError(t, conn.SetDeadline(time.Now().Add(testWait)))
	_, err := fmt.Fprintln(conn, request)
	require.NoError(t, err)
	dec := json.NewDecoder(conn)
	var got frame
	require.NoError(t, dec.Decode(&got))
	require.ErrorIs(t, dec.Decode(&frame{}), io.EOF)
	return got
}

func TestSocketStatusByRequestIDIsReadOnly(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	st, err := session.OpenStore(
		f.layout.SessionsDir(),
		testPool,
		lock,
		session.Limits{MaxConcurrent: 2},
	)
	require.NoError(t, err)
	defer func() { require.NoError(t, st.Close()) }()
	adm, err := st.Admit("known")
	require.NoError(t, err)
	api := socketAPI{store: st}
	require.Equal(t, adm.Session.ID, api.query(request{Op: opStatus, RequestID: "known"}).Record.ID)
	require.Equal(t, "error", api.query(request{Op: opStatus, RequestID: missingName}).Type)
	got, err := st.List()
	require.NoError(t, err)
	require.Equal(t, []session.Session{adm.Session}, got)
}

func TestListFrameIsCapped(t *testing.T) {
	for _, size := range []int{999, 1000, 1001} {
		f := listFrame(make([]session.Session, size))
		require.Len(t, f.Sessions, min(size, 1000))
		require.Equal(t, size > 1000, f.Truncated)
	}
}

func TestStatusRequiresExactlyOneSelector(t *testing.T) {
	api := socketAPI{}
	for name, req := range map[string]request{
		"neither": {Op: opStatus},
		"both":    {Op: opStatus, Session: "s", RequestID: "k"},
	} {
		t.Run(name, func(t *testing.T) {
			got := api.query(req)
			require.Equal(t, frameError, got.Type)
			require.Equal(t, "invalid_request", got.Code)
			require.Nil(t, got.Record)
		})
	}
}

func TestQueryStoreFailuresAreInternalErrors(t *testing.T) {
	f := newFixture(t)
	id := f.busyRecord(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	st, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	adm, err := st.Admit("keyed")
	require.NoError(t, err)
	api := socketAPI{store: st}
	require.NoError(t, os.WriteFile(
		filepath.Join(f.layout.SessionsDir(), id+".json"), []byte("{"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(f.layout.SessionsDir(), adm.Session.ID+".json"), []byte("{"), 0o600))
	for name, req := range map[string]request{
		"list":       {Op: opList},
		"by session": {Op: opStatus, Session: id},
		"by key":     {Op: opStatus, RequestID: "keyed"},
	} {
		t.Run(name, func(t *testing.T) {
			got := api.query(req)
			require.Equal(t, internalFrame(), got)
		})
	}
	require.NoError(t, st.Close())
	require.NoError(t, lock.Release())
}

func TestQueryUnavailableSessionsAreInvalidRequests(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	st, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.Limits{MaxConcurrent: 1})
	require.NoError(t, err)
	defer func() { require.NoError(t, st.Close()) }()
	api := socketAPI{store: st}
	missing, err := session.NewID(testPool)
	require.NoError(t, err)
	for name, req := range map[string]request{
		"unknown id":     {Op: opStatus, Session: missing},
		"malformed id":   {Op: opStatus, Session: "../x"},
		"unknown key":    {Op: opStatus, RequestID: missingName},
		"control in key": {Op: opStatus, RequestID: "a\x01b"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, invalidFrame(unavailableSession), api.query(req))
		})
	}
}
