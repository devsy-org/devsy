package workspacemove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

type Host struct {
	Name       string `json:"name"`
	DockerHost string `json:"dockerHost"`
}

var ErrStreamCut = errors.New("stream cut")

func (h Host) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = os.Environ()
	if h.DockerHost != "" {
		cmd.Env = append(cmd.Env, "DOCKER_HOST="+h.DockerHost)
	}
	return cmd
}

func (h Host) Run(ctx context.Context, args ...string) (string, error) {
	cmd := h.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf(
			"%s: docker %s: %v: %s",
			h.Name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()),
		)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (h Host) Exists(ctx context.Context, kind, name string) bool {
	_, err := h.Run(ctx, kind, "inspect", name)
	return err == nil
}

type StreamResult struct {
	Bytes  int64
	SHA256 string
}

type cutWriter struct {
	w     io.Writer
	left  int64
	limit bool
}

func (c *cutWriter) Write(p []byte) (int, error) {
	if c.limit {
		if c.left <= 0 {
			return 0, ErrStreamCut
		}
		if int64(len(p)) > c.left {
			n, _ := c.w.Write(p[:c.left])
			c.left = 0
			return n, ErrStreamCut
		}
		c.left -= int64(len(p))
	}
	return c.w.Write(p)
}

func Stream(
	ctx context.Context,
	from Host, fromArgs []string,
	to Host, toArgs []string,
	cutAfter int64,
) (StreamResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	src := from.command(ctx, fromArgs...)
	dst := to.command(ctx, toArgs...)
	var srcErr, dstErr bytes.Buffer
	src.Stderr = &srcErr
	dst.Stderr = &dstErr
	dst.Stdout = io.Discard

	out, err := src.StdoutPipe()
	if err != nil {
		return StreamResult{}, err
	}
	in, err := dst.StdinPipe()
	if err != nil {
		return StreamResult{}, err
	}
	if err := src.Start(); err != nil {
		return StreamResult{}, err
	}
	if err := dst.Start(); err != nil {
		cancel()
		_ = src.Wait()
		return StreamResult{}, err
	}

	hasher := sha256.New()
	sink := &cutWriter{w: io.MultiWriter(in, hasher), left: cutAfter, limit: cutAfter > 0}
	n, copyErr := io.Copy(sink, out)
	_ = in.Close()
	if copyErr != nil {
		cancel()
	}
	srcWait := src.Wait()
	dstWait := dst.Wait()

	result := StreamResult{Bytes: n, SHA256: hex.EncodeToString(hasher.Sum(nil))}
	switch {
	case copyErr != nil:
		return result, fmt.Errorf("copy %s to %s: %w", from.Name, to.Name, copyErr)
	case srcWait != nil:
		return result, fmt.Errorf(
			"%s: docker %s: %v: %s",
			from.Name, strings.Join(fromArgs, " "), srcWait, strings.TrimSpace(srcErr.String()),
		)
	case dstWait != nil:
		return result, fmt.Errorf(
			"%s: docker %s: %v: %s",
			to.Name, strings.Join(toArgs, " "), dstWait, strings.TrimSpace(dstErr.String()),
		)
	}
	return result, nil
}
