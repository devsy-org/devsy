package cmdinternal

import (
	"net"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
)

// TestNewBrowserTunnelCmd_OpenBrowserFlag locks down the flag plumbing for
// --open-browser. Without this wiring the helper has no way to know it
// should launch a host browser, since the parent CLI no longer owns that.
func TestNewBrowserTunnelCmd_OpenBrowserFlag(t *testing.T) {
	gf := &flags.GlobalFlags{}
	c := NewBrowserTunnelCmd(gf)
	if err := c.ParseFlags([]string{
		"--workspace", "ws",
		"--target-url", "http://localhost:1234",
		"--open-browser",
	}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	openFlag := c.Flags().Lookup(names.OpenBrowser)
	if openFlag == nil {
		t.Fatal("--open-browser flag not registered")
	}
	if openFlag.Value.String() != "true" {
		t.Errorf("--open-browser = %q, want true", openFlag.Value.String())
	}

	// Default (flag absent) is false.
	gf2 := &flags.GlobalFlags{}
	c2 := NewBrowserTunnelCmd(gf2)
	if err := c2.ParseFlags([]string{"--workspace", "ws"}); err != nil {
		t.Fatalf("ParseFlags (default): %v", err)
	}
	if c2.Flags().Lookup(names.OpenBrowser).Value.String() != "false" {
		t.Errorf("--open-browser default = %q, want false",
			c2.Flags().Lookup(names.OpenBrowser).Value.String())
	}
}

func TestParseInheritedListenerEntry_Errors(t *testing.T) {
	const (
		invalidFD = "invalid fd in --inherit-listener"
		emptyHost = "empty host:port"
		smallFD   = "must be >= 3"
	)
	tests := []struct {
		name      string
		entry     string
		wantInErr string
	}{
		{
			name:      "no equals sign",
			entry:     "no-equals-sign",
			wantInErr: "expected host:port=fd",
		},
		{
			name:      "non-numeric fd",
			entry:     "localhost:10800=notanumber",
			wantInErr: "invalid fd",
		},
		{
			name:      "negative fd",
			entry:     "localhost:10800=-1",
			wantInErr: smallFD,
		},
		{
			name:      "stdio fd (must be >= 3)",
			entry:     "localhost:10800=2",
			wantInErr: smallFD,
		},
		{
			name:      "empty host",
			entry:     "=2",
			wantInErr: emptyHost,
		},
		{name: "empty fd", entry: "localhost:10800=", wantInErr: invalidFD},
		{name: "plus sign fd", entry: "localhost:10800=+5", wantInErr: invalidFD},
		{name: "leading zero fd", entry: "localhost:10800=05", wantInErr: invalidFD},
		{name: "negative zero fd", entry: "localhost:10800=-0", wantInErr: invalidFD},
		{name: "fd aliasing fd 3", entry: "localhost:10800=4294967299", wantInErr: invalidFD},
		{name: "fd above int32", entry: "localhost:10800=2147483648", wantInErr: invalidFD},
		{name: "equals only", entry: "=", wantInErr: emptyHost},
		{name: "empty host wins over bad fd", entry: "=notanumber", wantInErr: emptyHost},
		{name: "two equals split at the last, small fd", entry: "a=b=2", wantInErr: smallFD},
		{name: "two equals, non-numeric last part", entry: "a=2=x", wantInErr: invalidFD},
		{
			name:      "trailing separator after a valid-looking pair",
			entry:     "localhost:10800=2=",
			wantInErr: invalidFD,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireEntryFails(t, tt.entry, tt.wantInErr)
		})
	}
}

func requireEntryFails(t *testing.T, entry, wantInErr string) {
	t.Helper()
	host, l, err := parseInheritedListenerEntry(entry)
	if err == nil {
		closeIfOpen(l)
		t.Fatalf("expected error containing %q, got nil (host=%q)", wantInErr, host)
	}
	if l != nil {
		closeIfOpen(l)
		t.Errorf("expected nil listener on error, got non-nil")
	}
	assertEntryError(t, host, err, wantInErr)
}

func closeIfOpen(l net.Listener) {
	if l != nil {
		_ = l.Close()
	}
}

func assertEntryError(t *testing.T, host string, err error, wantInErr string) {
	t.Helper()
	if host != "" {
		t.Errorf("expected empty host on error, got %q", host)
	}
	if !strings.Contains(err.Error(), wantInErr) {
		t.Errorf("error %q does not contain %q", err.Error(), wantInErr)
	}
}
