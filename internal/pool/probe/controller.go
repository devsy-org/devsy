package probe

import (
	"context"
	"errors"
	"net/netip"
	"path"
	"time"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	CommandName = "egress-probe"

	OK         = provider.PolicyOK
	Failed     = provider.PolicyFailed
	Unverified = provider.PolicyUnverified
)

var ErrProxyAddress = errors.New("--proxy must be a private IP address with a nonzero port")

// ErrRefused classifies a probe refused on locking or ownership grounds.
var ErrRefused = errors.New("egress probe exec refused")

// Host describes an exception to enforcement verification. The zero value can verify.
type Host struct {
	Unverifiable bool
	Isolated     bool
}

type Verdict struct {
	Status       string
	FailedChecks []string
}

type Execer interface {
	Exec(
		ctx context.Context,
		pool, sessionID string,
		req provider.ExecRequest,
	) (provider.ExecResult, error)
}

// Runner runs a probe request and returns the bounded result of the process.
type Runner func(context.Context, provider.ExecRequest) (provider.ExecResult, error)

type RunOptions struct {
	Pool       string
	Session    string
	BinaryPath string
	Proxy      netip.AddrPort
	Host       Host
}

// ValidProxy accepts only RFC 1918 or ULA addresses with a nonzero port.
func ValidProxy(proxy netip.AddrPort) bool {
	addr := proxy.Addr()
	return proxy.Port() != 0 && addr.Zone() == "" && !addr.Is4In6() && addr.IsPrivate()
}

// Request builds the argv for the Linux workspace, regardless of the controller OS.
func Request(binaryPath string, proxy netip.AddrPort) (provider.ExecRequest, error) {
	if !path.IsAbs(binaryPath) || binaryPath == "/" || path.Clean(binaryPath) != binaryPath {
		return provider.ExecRequest{}, provider.ErrInvalidExec
	}
	if !ValidProxy(proxy) {
		return provider.ExecRequest{}, ErrProxyAddress
	}
	req := provider.ExecRequest{
		Argv: []string{binaryPath, "internal", CommandName, "--proxy", proxy.String()},
		Unset: []string{
			"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "FTP_PROXY", "NO_PROXY",
			"http_proxy", "https_proxy", "all_proxy", "ftp_proxy", "no_proxy",
		},
		Timeout:   20 * time.Second,
		MaxStdout: outputCap,
		MaxStderr: outputCap,
	}
	return req, provider.CheckExec(req)
}

func (h Host) checkName(i int) string {
	if h.Isolated && checkNames[i] == DNSEmbedded {
		return ProxyClosed
	}
	return checkNames[i]
}

// Judge fails closed even if called with a report that did not go through Parse.
func Judge(report Report, host Host) Verdict {
	if !report.valid() {
		return Verdict{Status: Failed}
	}
	verdict := Verdict{Status: OK}
	if host.Unverifiable {
		verdict.Status = Unverified
	}
	for i, check := range report.Checks {
		expected := Blocked
		if check.Name == ProxyTCP || check.Name == DNSEmbedded {
			expected = Reached
		}
		if check.Name != host.checkName(i) || check.Result != expected {
			verdict.Status = Failed
			verdict.FailedChecks = append(verdict.FailedChecks, check.Name)
		}
	}
	return verdict
}

// Run returns errors for caller cancellation, invalid arguments, or exec refusals.
// Refusals match ErrRefused and the original exec error. Other exec and report
// failures return a failed verdict with no error or raw output.
func Run(ctx context.Context, ex Execer, opts RunOptions) (Verdict, error) {
	if ex == nil {
		return Verdict{Status: Failed}, provider.ErrInvalidExec
	}
	run := func(ctx context.Context, req provider.ExecRequest) (provider.ExecResult, error) {
		return ex.Exec(ctx, opts.Pool, opts.Session, req)
	}
	return RunWith(ctx, run, opts)
}

// RunWith verifies egress using a runner already bound to the session.
func RunWith(ctx context.Context, run Runner, opts RunOptions) (Verdict, error) {
	failed := Verdict{Status: Failed}
	if run == nil {
		return failed, provider.ErrInvalidExec
	}
	if !poolconfig.ValidPoolName(opts.Pool) {
		return failed, provider.ErrInvalidPool
	}
	if !session.OwnsID(opts.Pool, opts.Session) {
		return failed, provider.ErrInvalidSession
	}
	req, err := Request(opts.BinaryPath, opts.Proxy)
	if err != nil {
		return failed, err
	}
	result, err := run(ctx, req)
	if ctx.Err() != nil {
		return failed, ctx.Err()
	}
	if err != nil {
		return failed, classifyExecError(err)
	}
	return judgeResult(result, opts.Host, failed), nil
}

func classifyExecError(err error) error {
	if errors.Is(err, ErrRefused) {
		return err
	}
	if errors.Is(err, session.ErrPoolLocked) || errors.Is(err, provider.ErrPoolRoot) ||
		errors.Is(err, provider.ErrOwnershipUnverified) {
		return errors.Join(ErrRefused, err)
	}
	return nil
}

func judgeResult(result provider.ExecResult, host Host, failed Verdict) Verdict {
	report, err := Parse(result)
	if err != nil {
		return failed
	}
	return Judge(report, host)
}
