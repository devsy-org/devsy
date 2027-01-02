package terminal

import (
	"encoding/binary"
	"fmt"
	"io"
	"regexp"
)

const Command = "terminal"

const (
	frameData byte = iota
	frameSize

	maxFrame    = 32 * 1024
	sizeBytes   = 4
	headerBytes = 3
)

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf(
			"session name %q must be 1 to 40 letters, digits, dots, dashes or underscores", name)
	}
	return nil
}

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	frame := make([]byte, headerBytes+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint16(frame[1:], uint16(len(payload))) //nolint:gosec // at most maxFrame
	copy(frame[headerBytes:], payload)
	_, err := w.Write(frame)
	return err
}

func readFrame(r io.Reader) (kind byte, payload []byte, err error) {
	var header [headerBytes]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	payload = make([]byte, binary.BigEndian.Uint16(header[1:]))
	_, err = io.ReadFull(r, payload)
	return header[0], payload, err
}

type history struct {
	limit int
	data  []byte
}

func (h *history) add(p []byte) {
	h.data = append(h.data, p...)
	if over := len(h.data) - h.limit; over > 0 {
		h.data = append(h.data[:0], h.data[over:]...)
	}
}
