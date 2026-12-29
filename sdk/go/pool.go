package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type PoolSession struct {
	ID        string     `json:"id"`
	Pool      string     `json:"pool"`
	State     string     `json:"state"`
	Created   time.Time  `json:"created"`
	Updated   time.Time  `json:"updated"`
	Reason    string     `json:"reason,omitempty"`
	EndReason string     `json:"end_reason,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	ExitCode  *int       `json:"exit_code,omitempty"`
}

type PoolSessionList struct {
	Sessions  []PoolSession `json:"sessions"`
	Truncated bool          `json:"truncated"`
}

func (c *Client) PoolList(ctx context.Context, pool string) (*PoolSessionList, error) {
	out, err := c.run(ctx, invocation{args: []string{cmdPool, "list", "--", pool}})
	if err != nil {
		return nil, err
	}
	var list PoolSessionList
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("devsy: read pool sessions: %w", err)
	}
	if list.Sessions == nil {
		return nil, errors.New("devsy: pool returned no session list")
	}
	return &list, nil
}

func (c *Client) PoolStatus(ctx context.Context, pool, session string) (*PoolSession, error) {
	return c.poolStatus(ctx, []string{cmdPool, cmdStatus, "--", pool, session})
}

func (c *Client) PoolStatusByRequest(
	ctx context.Context, pool, requestID string,
) (*PoolSession, error) {
	if requestID == "" {
		return nil, errors.New("a request ID is required")
	}
	return c.poolStatus(ctx, []string{cmdPool, cmdStatus, "--request-id=" + requestID, "--", pool})
}

func (c *Client) poolStatus(ctx context.Context, args []string) (*PoolSession, error) {
	out, err := c.run(ctx, invocation{args: args})
	if err != nil {
		return nil, err
	}
	var record PoolSession
	if err := json.Unmarshal(out, &record); err != nil {
		return nil, fmt.Errorf("devsy: read pool session: %w", err)
	}
	if record.ID == "" {
		return nil, errors.New("devsy: pool returned no session")
	}
	return &record, nil
}
