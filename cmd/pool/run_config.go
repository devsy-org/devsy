package pool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

type pinnedConfig struct {
	ctx         context.Context
	dir, commit string
}

var errConfigBlob = errors.New("cannot read pinned configuration blob")

func (p pinnedConfig) read(name string, maxBytes int64) ([]byte, error) {
	if strings.ContainsAny(name, "\n\r") {
		return nil, errConfigBlob
	}
	git := exec.CommandContext(p.ctx, "git", "cat-file", "--batch", "--follow-symlinks")
	setCheckoutEnv(p.dir, git)
	git.Stdin = strings.NewReader(p.commit + ":" + name + "\n")
	raw, err := readGitOutput(git, maxBytes+128)
	if err != nil {
		return nil, errConfigBlob
	}
	return configBlob(raw, maxBytes)
}

func readGitOutput(git *exec.Cmd, limit int64) ([]byte, error) {
	out, err := git.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Close() }()
	if err := git.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(out, limit))
	_ = out.Close()
	return data, errors.Join(err, git.Wait())
}

func configBlob(raw []byte, maxBytes int64) ([]byte, error) {
	header, body, found := bytes.Cut(raw, []byte{'\n'})
	size, err := configBlobSize(header)
	if !found || err != nil || size < 0 || size > maxBytes || int64(len(body)) != size+1 ||
		body[size] != '\n' {
		return nil, errConfigBlob
	}
	return body[:size], nil
}

func configBlobSize(header []byte) (int64, error) {
	fields := strings.Fields(string(header))
	if len(fields) != 3 || !pinnedCommit.MatchString(fields[0]) || fields[1] != "blob" {
		return 0, errConfigBlob
	}
	return strconv.ParseInt(fields[2], 10, 64)
}
