package devsy

import (
	"context"
	"encoding/json"
	"errors"
)

type AgentInboxGroup string

const (
	AgentInboxWaiting AgentInboxGroup = "waiting"
	AgentInboxReview  AgentInboxGroup = "review"
	AgentInboxWorking AgentInboxGroup = "working"
)

type AgentInboxOptions struct {
	Workspace string
	Group     AgentInboxGroup
}

type AgentInboxItem struct {
	Group      AgentInboxGroup `json:"group"`
	Workspace  string          `json:"workspace"`
	Name       string          `json:"name"`
	Status     string          `json:"status"`
	Task       string          `json:"task"`
	Turn       int             `json:"turn"`
	Files      int             `json:"files"`
	Added      int             `json:"added"`
	Removed    int             `json:"removed"`
	Agent      *string         `json:"agent,omitempty"`
	Question   *string         `json:"question,omitempty"`
	QuestionID *string         `json:"questionId,omitempty"`
	Error      *string         `json:"error,omitempty"`
	Options    []string        `json:"options,omitzero"`
}

type AgentInboxResult struct {
	Items       []AgentInboxItem `json:"items"`
	Unreachable []string         `json:"unreachable"`
}

func (c *Client) AgentInbox(
	ctx context.Context, opts AgentInboxOptions,
) (*AgentInboxResult, error) {
	args := []string{"inbox"}
	if opts.Group != "" {
		args = append(args, "--group="+string(opts.Group))
	}
	if opts.Workspace != "" {
		args = append(args, "--", opts.Workspace)
	}
	out, err := c.run(ctx, invocation{args: args})
	if err != nil {
		return nil, err
	}
	return parseAgentInbox(out)
}

var errInvalidInbox = errors.New("devsy: invalid agent inbox result")

func parseAgentInbox(out []byte) (*AgentInboxResult, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(out, &fields) != nil {
		return nil, errInvalidInbox
	}
	var rawItems []json.RawMessage
	var unreachable inboxStringList
	if !decodeInboxField(fields["items"], &rawItems) ||
		!decodeInboxField(fields["unreachable"], &unreachable) {
		return nil, errInvalidInbox
	}
	items := make([]AgentInboxItem, len(rawItems))
	for i, raw := range rawItems {
		if err := decodeInboxItem(raw, &items[i]); err != nil {
			return nil, err
		}
	}
	return &AgentInboxResult{Items: items, Unreachable: unreachable}, nil
}

func decodeInboxItem(raw json.RawMessage, item *AgentInboxItem) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return errInvalidInbox
	}
	for name, target := range map[string]any{
		"group": &item.Group, "workspace": &item.Workspace, "name": &item.Name,
		"status": &item.Status, "task": &item.Task, "turn": &item.Turn,
		"files": &item.Files, "added": &item.Added, "removed": &item.Removed,
	} {
		if !decodeInboxField(fields[name], target) {
			return errInvalidInbox
		}
	}
	switch item.Group {
	case AgentInboxWaiting, AgentInboxReview, AgentInboxWorking:
		return decodeInboxOptionalFields(fields, item)
	default:
		return errInvalidInbox
	}
}

func decodeInboxOptionalFields(fields map[string]json.RawMessage, item *AgentInboxItem) error {
	var options inboxStringList
	for name, target := range map[string]any{
		"agent": &item.Agent, "question": &item.Question, "questionId": &item.QuestionID,
		"error": &item.Error, "options": &options,
	} {
		if raw, ok := fields[name]; ok && !decodeInboxField(raw, target) {
			return errInvalidInbox
		}
	}
	item.Options = options
	return nil
}

func decodeInboxField(raw json.RawMessage, target any) bool {
	return string(raw) != "null" && json.Unmarshal(raw, target) == nil
}

type inboxStringList []string

func (list *inboxStringList) UnmarshalJSON(data []byte) error {
	var values []*string
	if json.Unmarshal(data, &values) != nil || values == nil {
		return errInvalidInbox
	}
	decoded := make(inboxStringList, len(values))
	for i, value := range values {
		if value == nil {
			return errInvalidInbox
		}
		decoded[i] = *value
	}
	*list = decoded
	return nil
}
