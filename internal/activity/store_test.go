package activity

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func appendFor(t *testing.T, store *Store, workspace string) Event {
	t.Helper()
	event, err := store.Append(Event{Kind: WorkspaceStart, Workspace: Workspace{Name: workspace}})
	require.NoError(t, err)
	return event
}

func TestStorePagesBySequence(t *testing.T) {
	store := NewStore(t.TempDir())

	empty, err := store.Read(Query{})
	require.NoError(t, err)
	assert.NotEmpty(t, empty.Log)
	assert.Empty(t, empty.Events)

	for _, name := range []string{"a", "b", "a"} {
		appendFor(t, store, name)
	}

	first, err := store.Read(Query{Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, empty.Log, first.Log)
	assert.EqualValues(t, 1, first.First)
	assert.EqualValues(t, 2, first.Next)
	assert.Len(t, first.Events, 2)

	rest, err := store.Read(Query{After: first.Next})
	require.NoError(t, err)
	require.Len(t, rest.Events, 1)
	assert.EqualValues(t, 3, rest.Next)

	onlyB, err := store.Read(Query{Workspace: "b"})
	require.NoError(t, err)
	require.Len(t, onlyB.Events, 1)
	assert.EqualValues(t, 3, onlyB.Next)
}

func TestStoreKeepsSequenceAcrossRotation(t *testing.T) {
	store := NewStore(t.TempDir())
	store.maxBytes = 2000
	var last Event
	for range 50 {
		last = appendFor(t, store, "a")
	}

	page, err := store.Read(Query{})
	require.NoError(t, err)
	assert.Greater(t, page.First, uint64(1))
	assert.EqualValues(t, 50, last.Seq)
	assert.EqualValues(t, 50, page.Next)
	assert.Len(t, page.Events, int(50-page.First+1))
}

func TestStoreGivesConcurrentWritersDistinctSequences(t *testing.T) {
	dir := t.TempDir()
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() { appendFor(t, NewStore(dir), "a") })
	}
	group.Wait()

	page, err := NewStore(dir).Read(Query{})
	require.NoError(t, err)
	seen := map[uint64]bool{}
	for _, event := range page.Events {
		seen[event.Seq] = true
	}
	assert.Len(t, seen, 20)
}
