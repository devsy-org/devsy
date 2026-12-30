package agent

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/stretchr/testify/require"
)

const (
	firstWorkspace  = "one"
	secondWorkspace = "two"
	inboxQuestion   = "Which?"
)

func TestInboxShowsOlderQuestionsButNotOlderChanges(t *testing.T) {
	views := []View{
		{
			Workspace: firstWorkspace,
			State:     &agenttask.State{Name: fixName, Status: agenttask.StatusDone, Files: 1},
		},
		{
			Workspace: firstWorkspace,
			State:     &agenttask.State{Name: "old", Status: agenttask.StatusDone, Files: 2},
		},
		{Workspace: firstWorkspace, State: &agenttask.State{
			Name: askName, Status: agenttask.StatusWaiting, Question: inboxQuestion, Turn: 2,
			QuestionID: "q2", Options: []string{"first", "second"}, Command: "not for display",
		}},
		{Workspace: secondWorkspace, Unreachable: "no connection"},
		{
			Workspace: "three",
			State:     &agenttask.State{Status: agenttask.StatusRunning, Task: "work"},
		},
	}
	queue := selectInbox(views, "")
	require.Len(t, queue.Items, 3)
	require.Equal(t, []string{secondWorkspace}, queue.Unreachable)
	var text bytes.Buffer
	c := client{context: teamContext}
	require.NoError(t, c.writeInbox(&text, queue))
	require.Contains(
		t,
		text.String(),
		"devsy agent answer one --name=ask --question-id=q2 --context=team",
	)
	require.Contains(t, text.String(), inboxQuestion)
	require.Contains(t, text.String(), "devsy agent review one fix --context=team")
	require.Contains(t, text.String(), "Not checked: two")
	require.NotContains(t, text.String(), "old")
	filtered := selectInbox(views, inboxWaiting)
	data, err := json.Marshal(filtered)
	require.NoError(t, err)
	require.JSONEq(t, `{"items":[{"workspace":"one","name":"ask","task":"","group":"waiting",
		"status":"waiting","turn":2,"question":"Which?","questionId":"q2","options":["first","second"],
		"files":0,"added":0,"removed":0}],"unreachable":["two"]}`, string(data))
}

func TestInboxDoesNotPromoteAnOldTask(t *testing.T) {
	for _, state := range []*agenttask.State{
		{Status: agenttask.StatusStopped},
		{Status: agenttask.StatusDone},
		{Status: agenttask.StatusDone, Files: 1, Kept: true},
		{Status: agenttask.StatusDone, Files: 1, Discarded: true},
	} {
		views := []View{
			{Workspace: firstWorkspace, State: state},
			{
				Workspace: firstWorkspace,
				State:     &agenttask.State{Status: agenttask.StatusDone, Files: 1},
			},
		}
		data, err := json.Marshal(selectInbox(views, ""))
		require.NoError(t, err)
		require.JSONEq(t, `{"items":[],"unreachable":[]}`, string(data))
	}
}

func TestInboxSeparatesProblemsFromWork(t *testing.T) {
	for _, status := range []agenttask.Status{
		agenttask.StatusFailed, agenttask.StatusInterrupted, agenttask.StatusNoLogin,
	} {
		views := []View{
			{Workspace: firstWorkspace, State: &agenttask.State{Status: status}},
			{Workspace: secondWorkspace, State: &agenttask.State{Status: agenttask.StatusRunning}},
		}
		require.Equal(t, firstWorkspace, selectInbox(views, inboxWaiting).Items[0].Workspace)
		require.Equal(t, secondWorkspace, selectInbox(views, inboxWorking).Items[0].Workspace)
		require.Empty(t, selectInbox(views, inboxReview).Items)
	}
}

func TestInboxFailsOnNamedLookupError(t *testing.T) {
	c, fake := testClient(failing("workspace is not running"))
	tasks := &Tasks{client: c}
	_, err := tasks.Inbox(t.Context(), firstWorkspace, "invalid")
	require.ErrorContains(t, err, "group")
	_, err = tasks.Inbox(t.Context(), "--help", "")
	require.ErrorContains(t, err, "workspace")
	require.Empty(t, fake.scripts)
	_, err = tasks.Inbox(t.Context(), firstWorkspace, inboxReview)
	require.ErrorIs(t, err, errUnreachable)
	require.Len(t, fake.scripts, 1)
	require.Contains(t, fake.scripts[0], "'status'")
}
