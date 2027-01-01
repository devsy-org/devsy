package pool

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/devsy-org/devsy/internal/output"
)

const detachFlag = "detach"

type detachedOutput struct {
	format string
	stdout io.Writer
}

type detachedRun struct {
	Session   string `json:"session"`
	RequestID string `json:"request_id"`
}

func startDetached(ctx context.Context, socket string, req runRequest, out detachedOutput) error {
	mode, err := output.ResolveMode(out.format)
	if err != nil {
		return err
	}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(line) > maxRunLine {
		return errors.New("pool run request exceeds 64 KiB")
	}
	conn, closeConn, err := sendRequest(ctx, socket, line)
	if err != nil {
		return err
	}
	defer closeConn()
	run, err := readAccepted(conn)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out.stdout).Encode(run)
	}
	_, err = fmt.Fprintln(out.stdout, run.Session)
	return err
}

func readAccepted(r io.Reader) (detachedRun, error) {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 4096), maxRunLine)
	if !lines.Scan() {
		return detachedRun{}, errors.Join(
			errors.New("pool closed before accepting the job"),
			lines.Err(),
		)
	}
	var frame struct {
		runFrame
		detachedRun
	}
	if err := json.Unmarshal(lines.Bytes(), &frame); err != nil {
		return detachedRun{}, errors.New("invalid pool run frame")
	}
	switch frame.Type {
	case "accepted":
		return frame.detachedRun, nil
	case poolErrorFrame:
		return detachedRun{}, runOutput{}.writeFrame(frame.runFrame)
	default:
		return detachedRun{}, errors.New("invalid pool run frame")
	}
}
