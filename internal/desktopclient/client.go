package desktopclient

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/desktop"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

const maxScreenshot = 32 << 20

type Client struct {
	Record  workspaceaddress.Record
	connect workspaceaddress.Connector
}

func Find(contextName, providerName, selector string) (*Client, error) {
	devsyConfig, err := config.LoadConfig(contextName, providerName)
	if err != nil {
		return nil, err
	}
	registry, err := workspaceaddress.Open()
	if err != nil {
		return nil, err
	}
	records, err := registry.List()
	if err != nil {
		return nil, err
	}
	id := workspace2.ResolveID(selector)
	for _, record := range records {
		if record.Context == devsyConfig.DefaultContext &&
			(record.Workspace == selector || record.Workspace == id) {
			return &Client{Record: record, connect: workspaceaddress.ConnectSSH}, nil
		}
	}
	return nil, fmt.Errorf(
		"%w: %q has no address, start it with 'devsy workspace up %s --desktop'",
		clierr.ErrWorkspaceNotRunning, selector, selector)
}

func (c *Client) Password(ctx context.Context) (string, error) {
	out, err := c.output(ctx, `cat "`+desktop.PasswordFile+`"`)
	if err != nil {
		return "", c.missing(err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (c *Client) Screenshot(ctx context.Context) ([]byte, error) {
	out, err := c.output(ctx, desktop.Command+" screenshot")
	if err != nil {
		return nil, c.failed(ctx, err)
	}
	if len(out) > maxScreenshot {
		return nil, errors.New("the screenshot is too large")
	}
	return out, nil
}

func (c *Client) Click(ctx context.Context, x, y, button int) error {
	if x < 0 || y < 0 || button < 1 || button > 9 {
		return errors.New("x and y must be 0 or more, and the button 1 to 9")
	}
	return c.action(ctx, "click", strconv.Itoa(x), strconv.Itoa(y), strconv.Itoa(button))
}

func (c *Client) Type(ctx context.Context, text string) error {
	if text == "" {
		return errors.New("there is no text to type")
	}
	return c.action(ctx, "type", text)
}

func (c *Client) Key(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return errors.New("there are no keys to press")
	}
	return c.action(ctx, "key", keys...)
}

func (c *Client) TaskScreenshots(ctx context.Context, task, folder string) ([]string, error) {
	if err := agenttask.ValidName(task); err != nil {
		return nil, err
	}
	out, err := c.output(ctx, `d="$HOME/.devsy-desktop/shots/`+task+
		`"; if [ -d "$d" ]; then tar -C "$d" -cf - .; fi`)
	if err != nil {
		return nil, err
	}
	return unpackScreenshots(bytes.NewReader(out), folder)
}

func unpackScreenshots(archive io.Reader, folder string) ([]string, error) {
	reader := tar.NewReader(archive)
	var saved []string
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return saved, nil
		}
		if err != nil {
			return saved, fmt.Errorf("read screenshots: %w", err)
		}
		name := filepath.Base(header.Name)
		if header.Typeflag != tar.TypeReg || filepath.Ext(name) != ".png" {
			continue
		}
		path, err := savePicture(reader, folder, name)
		if err != nil {
			return saved, err
		}
		saved = append(saved, path)
	}
}

func savePicture(picture io.Reader, folder, name string) (string, error) {
	data, err := io.ReadAll(io.LimitReader(picture, maxScreenshot+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxScreenshot {
		return "", errors.New("a screenshot is too large")
	}
	if err := os.MkdirAll(folder, 0o750); err != nil {
		return "", err
	}
	path := filepath.Join(folder, name)
	return path, os.WriteFile(path, data, 0o600)
}

func actionCommand(action string, args ...string) string {
	return desktop.Command + " " + shellescape.QuoteCommand(append([]string{action}, args...)) +
		" 2>&1"
}

func (c *Client) action(ctx context.Context, action string, args ...string) error {
	out, err := c.output(ctx, actionCommand(action, args...))
	if err == nil {
		return nil
	}
	if reason := strings.TrimSpace(string(out)); reason != "" {
		return fmt.Errorf("desktop %s failed: %s", action, reason)
	}
	return c.missing(err)
}

func (c *Client) failed(ctx context.Context, cause error) error {
	out, err := c.output(ctx, desktop.Command+" size 2>&1")
	if err != nil && len(bytes.TrimSpace(out)) > 0 {
		return fmt.Errorf("desktop screenshot failed: %s", bytes.TrimSpace(out))
	}
	return c.missing(cause)
}

func (c *Client) missing(err error) error {
	name := c.Record.Workspace
	return fmt.Errorf(
		"no desktop in %q, add one with 'devsy workspace up %s --desktop --recreate': %w",
		name, name, err)
}

func (c *Client) output(ctx context.Context, command string) ([]byte, error) {
	conn, err := c.connect(ctx, c.Record, workspaceaddress.Heartbeat)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return conn.Output(command)
}
