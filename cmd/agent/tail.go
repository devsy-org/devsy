package agent

import (
	"context"
	"io"
	"strings"

	"github.com/devsy-org/devsy/internal/tailbuffer"
)

const tailWindow = 256 << 10

func (c *client) tail(
	ctx context.Context,
	target [2]string,
	lines int,
	out io.Writer,
) (*follower, error) {
	recent := tailbuffer.New(4 * tailWindow)
	f := c.follower(target, recent, false)
	f.offset = -tailWindow
	if _, err := f.run(ctx); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(out, lastOutput(recent.String(), lines)); err != nil {
		return nil, err
	}
	return f, nil
}

func lastOutput(text string, lines int) string {
	body, ended := strings.CutSuffix(text, "\n")
	body = lastLines(body, lines)
	if ended {
		body += "\n"
	}
	return body
}
