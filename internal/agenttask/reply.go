package agenttask

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const ReplyMarker = "DEVSY-AGENT-TASK/1 "

type Reply struct {
	Error  string      `json:"error,omitempty"`
	State  *State      `json:"state,omitempty"`
	Tasks  []*State    `json:"tasks,omitempty"`
	Poll   *PollResult `json:"poll,omitempty"`
	Review *Review     `json:"review,omitempty"`
}

func WriteReply(w io.Writer, reply Reply) error {
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s%s\n", ReplyMarker, raw)
	return err
}

func ReadReply(output []byte) (*Reply, error) {
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		line, found := strings.CutPrefix(scanner.Text(), ReplyMarker)
		if !found {
			continue
		}
		reply := &Reply{}
		if err := json.Unmarshal([]byte(line), reply); err != nil {
			return nil, fmt.Errorf("read the workspace's answer: %w", err)
		}
		if reply.Error != "" {
			return nil, errors.New(reply.Error)
		}
		return reply, nil
	}
	return nil, ErrNoReply
}

var ErrNoReply = errors.New("the workspace gave no answer about agent tasks")

func EncodeRequest(request Request) (string, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func DecodeRequest(r io.Reader) (Request, error) {
	request := Request{}
	encoded, err := io.ReadAll(io.LimitReader(r, 8<<20))
	if err != nil {
		return request, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		return request, fmt.Errorf("read the request: %w", err)
	}
	err = json.Unmarshal(raw, &request)
	return request, err
}
