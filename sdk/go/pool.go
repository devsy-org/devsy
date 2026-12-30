package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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

type PoolWaitOptions struct {
	Timeout time.Duration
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
	return c.readPoolSession(ctx, []string{cmdPool, cmdStatus, "--", pool, session})
}

func (c *Client) PoolStatusByRequest(
	ctx context.Context, pool, requestID string,
) (*PoolSession, error) {
	if requestID == "" {
		return nil, errors.New("a request ID is required")
	}
	return c.readPoolSession(
		ctx,
		[]string{cmdPool, cmdStatus, "--request-id=" + requestID, "--", pool},
	)
}

func (c *Client) PoolWait(
	ctx context.Context, pool, session string, opts PoolWaitOptions,
) (*PoolSession, error) {
	if pool == "" || session == "" {
		return nil, errors.New("a pool name and session ID are required")
	}
	return c.poolWait(ctx, opts, "--", pool, session)
}

func (c *Client) PoolWaitByRequest(
	ctx context.Context, pool, requestID string, opts PoolWaitOptions,
) (*PoolSession, error) {
	if pool == "" || requestID == "" {
		return nil, errors.New("a pool name and request ID are required")
	}
	return c.poolWait(ctx, opts, "--request-id="+requestID, "--", pool)
}

func (c *Client) poolWait(
	ctx context.Context, opts PoolWaitOptions, selector ...string,
) (*PoolSession, error) {
	if opts.Timeout < 0 || opts.Timeout%time.Millisecond != 0 {
		return nil, errors.New("wait timeout must be a nonnegative number of milliseconds")
	}
	args := make([]string, 0, len(selector)+3)
	args = append(args, cmdPool, "wait")
	if opts.Timeout > 0 {
		args = append(args, "--timeout="+strconv.FormatInt(opts.Timeout.Milliseconds(), 10)+"ms")
	}
	return c.readPoolSession(ctx, append(args, selector...))
}

func (c *Client) readPoolSession(ctx context.Context, args []string) (*PoolSession, error) {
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
