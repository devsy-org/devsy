package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type AgentDiscardReceipt struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	Discarded bool   `json:"discarded"`
}

func (c *Client) AgentDiscardReviewed(
	ctx context.Context, workspace, name, reviewID string,
) (*AgentDiscardReceipt, error) {
	if err := checkNames(workspace, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reviewID) == "" {
		return nil, errors.New("a review ID is required")
	}
	args := []string{cmdAgent, "discard", "--review-id=" + reviewID, "--", workspace, name}
	out, err := c.run(ctx, invocation{args: args})
	if err != nil {
		return nil, err
	}
	return readDiscardReceipt(out, workspace, name)
}

func readDiscardReceipt(out []byte, workspace, name string) (*AgentDiscardReceipt, error) {
	var receipts []AgentDiscardReceipt
	if err := json.Unmarshal(out, &receipts); err != nil || len(receipts) != 1 ||
		receipts[0].Workspace != workspace || receipts[0].Name != name || !receipts[0].Discarded {
		return nil, errors.New("devsy: invalid discard receipt for the requested agent task")
	}
	return &receipts[0], nil
}
