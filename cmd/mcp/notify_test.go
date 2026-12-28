package mcp

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const oversizedLogName = "test"

func TestStreamLogsHandlesOversizedLine(t *testing.T) {
	if os.Getenv("DEVSY_TEST_OVERSIZED_LOG") == "1" {
		log.Init(log.Config{Level: "info"})
		restore := log.SuppressConsoleOutput()
		defer restore()
		server := sdkmcp.NewServer(
			&sdkmcp.Implementation{Name: oversizedLogName, Version: "1"},
			nil,
		)
		sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "log"}, func(
			ctx context.Context, req *sdkmcp.CallToolRequest, _ struct{},
		) (*sdkmcp.CallToolResult, any, error) {
			err := streamLogsToSession(ctx, req.Session, func() error {
				log.Info(strings.Repeat("x", 2*1024*1024))
				return nil
			})
			return nil, nil, err
		})
		clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
		ctx := context.Background()
		go func() { _ = server.Run(ctx, serverTransport) }()
		client := sdkmcp.NewClient(
			&sdkmcp.Implementation{Name: oversizedLogName, Version: "1"},
			nil,
		)
		session, err := client.Connect(ctx, clientTransport, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = session.Close() }()
		if _, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "log"}); err != nil {
			t.Fatal(err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext( //nolint:gosec // reruns this test binary
		ctx,
		os.Args[0],
		"-test.run=^TestStreamLogsHandlesOversizedLine$",
	)
	cmd.Env = append(os.Environ(), "DEVSY_TEST_OVERSIZED_LOG=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("oversized log blocked or failed: %v: %s", err, output)
	}
}
