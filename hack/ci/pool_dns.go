package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	tcpdump      = "tcpdump"
	controlProbe = "control-probe.devsy-pool-dns.test"
	leakProbe    = "leak-probe.devsy-pool-dns.test"
)

type dnsCapture struct {
	pcap, pid, log string
}

type dnsCaptureSummary struct {
	packets               int
	controlSeen, leakSeen bool
}

func poolDNSCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "start" && args[0] != "verify") {
		_, _ = fmt.Fprintln(stderr, "usage: ci pool-dns <start|verify>")
		return 2
	}
	err := runPoolDNS(args[0], stdout, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pool-dns: %v\n", err)
		return 1
	}
	return 0
}

func runPoolDNS(action string, stdout, stderr io.Writer) error {
	temp := os.Getenv("RUNNER_TEMP")
	if !filepath.IsAbs(temp) {
		return errors.New("RUNNER_TEMP must be an absolute path")
	}
	dir := filepath.Join(temp, "devsy-pool-dns")
	capture := dnsCapture{
		pcap: filepath.Join(dir, "dns.pcap"),
		pid:  filepath.Join(dir, "tcpdump.pid"),
		log:  filepath.Join(dir, "tcpdump.log"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if action == "start" {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
		return capture.start(ctx, stderr)
	}
	return capture.verify(ctx, stdout, stderr)
}

func (c dnsCapture) start(ctx context.Context, stderr io.Writer) error {
	dump, err := ensureTCPDump(ctx, stderr)
	if err != nil {
		return err
	}
	runner, err := user.Current()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(c.log, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := log.Close(); err != nil {
		return err
	}
	if err := runCaptureDaemon(
		ctx,
		stderr,
		"--start",
		"--background",
		"--make-pidfile",
		"--pidfile",
		c.pid,
		"--output",
		c.log,
		"--exec",
		dump,
		"--",
		"-i",
		"any",
		"-nn",
		"-s",
		"0",
		"-Z",
		runner.Username,
		"-w",
		c.pcap,
		"port",
		"53",
	); err != nil {
		return err
	}
	return c.waitListening(ctx)
}

func ensureTCPDump(ctx context.Context, stderr io.Writer) (string, error) {
	path, err := exec.LookPath(tcpdump)
	if err == nil {
		return path, nil
	}
	for _, args := range [][]string{{"update"}, {"install", "-y", tcpdump}} {
		spec := commandSpec{
			Name: sudoCmd, Args: append([]string{"-n", "apt-get"}, args...),
			Stdout: stderr, Stderr: stderr,
		}
		if err := (execRunner{}).Run(ctx, spec); err != nil {
			return "", err
		}
	}
	return exec.LookPath(tcpdump)
}

func (c dnsCapture) waitListening(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		log, err := os.ReadFile(filepath.Clean(c.log))
		if err != nil {
			return err
		}
		if bytes.Contains(log, []byte("listening on any")) {
			if _, err := os.Stat(c.pcap); err == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("tcpdump did not start: %s: %w", bytes.TrimSpace(log), ctx.Err())
		case <-tick.C:
		}
	}
}

func runCaptureDaemon(ctx context.Context, stderr io.Writer, args ...string) error {
	return (execRunner{}).Run(ctx, commandSpec{
		Name: sudoCmd, Args: append([]string{"-n", "start-stop-daemon"}, args...),
		Stdout: stderr, Stderr: stderr,
	})
}

func (c dnsCapture) verify(ctx context.Context, stdout, stderr io.Writer) error {
	defer func() { _ = os.Remove(c.pcap) }()
	dump, err := exec.LookPath(tcpdump)
	if err != nil {
		return err
	}
	if err := runCaptureDaemon(ctx, stderr, "--stop", "--retry", "INT/10",
		"--pidfile", c.pid, "--exec", dump); err != nil {
		return fmt.Errorf("stop tcpdump: %w", err)
	}
	log, err := os.ReadFile(filepath.Clean(c.log))
	if err != nil {
		return err
	}
	if !noDNSCaptureDrops.Match(log) {
		return errors.New("tcpdump did not report zero kernel packet drops")
	}
	var decoded bytes.Buffer
	err = (execRunner{}).Run(ctx, commandSpec{
		Name: dump, Args: []string{"-nn", "-r", c.pcap}, Stdout: &decoded, Stderr: stderr,
	})
	if err != nil {
		return err
	}
	summary, err := evaluateDNSCapture(decoded.String())
	_, _ = fmt.Fprintf(stdout, "DNS capture: packets=%d control_seen=%t leak_seen=%t\n",
		summary.packets, summary.controlSeen, summary.leakSeen)
	return err
}

var (
	noDNSCaptureDrops = regexp.MustCompile(`(?m)^0 packets? dropped by kernel$`)
	controlProbeRE    = dnsProbeRE(controlProbe)
	leakProbeRE       = dnsProbeRE(leakProbe)
)

func dnsProbeRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[[:space:].])` + regexp.QuoteMeta(name) + `([[:space:].]|$)`)
}

func evaluateDNSCapture(decoded string) (dnsCaptureSummary, error) {
	result := summarizeDNSCapture(decoded)
	switch {
	case result.packets == 0:
		return result, errors.New("DNS capture is empty")
	case result.leakSeen:
		return result, errors.New("isolated DNS probe escaped to the host")
	case !result.controlSeen:
		return result, errors.New("default bridge DNS control was not captured")
	default:
		return result, nil
	}
}

func summarizeDNSCapture(decoded string) dnsCaptureSummary {
	var result dnsCaptureSummary
	for line := range strings.Lines(decoded) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		result.packets++
		result.controlSeen = result.controlSeen || controlProbeRE.MatchString(line)
		result.leakSeen = result.leakSeen || leakProbeRE.MatchString(line)
	}
	return result
}
