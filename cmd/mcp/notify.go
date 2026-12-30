package mcp

import (
	"bufio"
	"context"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/devsy-org/devsy/pkg/log"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// streamLogsToSession runs fn while forwarding every pkg/log line produced
// by it (or any goroutine using the global logger) to the MCP client as a
// logging notification. The session lets clients display progress for
// long-running tools instead of seeing a single opaque pause.
//
// Lines from goroutines unrelated to fn are also forwarded for the duration
// - acceptable because the only long-running concurrent work the MCP server
// kicks off is the call itself.
func streamLogsToSession(
	ctx context.Context,
	session *sdkmcp.ServerSession,
	fn func() error,
) error {
	reader, writer := io.Pipe()
	removeSink := log.AddSink(writer)

	done := make(chan struct{})
	go func() {
		defer close(done)
		buffered := bufio.NewReader(reader)
		for {
			text, err := buffered.ReadString('\n')
			line := strings.TrimRight(text, "\r\n")
			for _, chunk := range splitLogLine(line) {
				//nolint:staticcheck // SA1019: deprecated per SEP-2577; no replacement in go-sdk v1.7.0
				_ = session.Log(ctx, &sdkmcp.LoggingMessageParams{
					Level:  "info",
					Logger: "devsy",
					Data:   chunk,
				})
			}
			if err != nil {
				return
			}
		}
	}()

	err := fn()

	removeSink()
	_ = writer.Close()
	<-done
	_ = reader.Close()
	return err
}

const maxLogNotificationBytes = 1 << 20

func splitLogLine(line string) []string {
	var chunks []string
	for len(line) > maxLogNotificationBytes {
		end := maxLogNotificationBytes
		for end > 0 && !utf8.RuneStart(line[end]) {
			end--
		}
		if end == 0 {
			end = maxLogNotificationBytes
		}
		chunks = append(chunks, line[:end])
		line = line[end:]
	}
	if line != "" {
		chunks = append(chunks, line)
	}
	return chunks
}
