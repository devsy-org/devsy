// Package logout implements `devsy logout`, which ends every gateway session
// the store holds and removes the stored logins.
package logout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/internal/gatewayerr"
	"github.com/devsy-org/devsy/pkg/platformclient"
	"github.com/devsy-org/devsy/pkg/platformclient/credstore"
	"github.com/spf13/cobra"
)

type credentialStore interface {
	LoadAll() credstore.Stored
	Delete() error
}

// Cmd holds the state of one `devsy logout` run.
type Cmd struct {
	Out    io.Writer
	ErrOut io.Writer

	// HTTPClient is optional. Nil selects the platform client default.
	HTTPClient *http.Client
	Store      credentialStore
	Now        func() time.Time
}

// outcome is the result of ending one stored login.
type outcome struct {
	gateway string
	message string
	err     error
}

// NewLogoutCmd creates the `devsy logout` command.
func NewLogoutCmd() *cobra.Command {
	c := &Cmd{Store: credstore.New(), Now: time.Now}
	return &cobra.Command{
		Use:   "logout",
		Short: "Log out of the Devsy platform gateway",
		Long: "End every gateway session the credential store holds and remove the " +
			"stored logins.\n\n" +
			"A login that the gateway already ended or that has expired is removed " +
			"without an error. If the gateway cannot be reached or asks you to wait, " +
			"the stored logins are kept so you can run the command again.",
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			c.Out = cobraCmd.OutOrStdout()
			c.ErrOut = cobraCmd.ErrOrStderr()
			return c.Run(cobraCmd.Context())
		},
	}
}

// Run ends every stored session and then deletes the stored logins. Every
// readable login is tried even when one fails, and nothing is deleted unless
// all of them are settled. Delete runs even when no login can be read, because
// a token may sit in a keychain that is locked.
func (c *Cmd) Run(ctx context.Context) error {
	stored := c.Store.LoadAll()
	c.warnAboutStore(stored)
	results := c.revokeAll(ctx, stored.Logins)
	if err := revokeFailure(results); err != nil {
		return err
	}
	if err := c.deleteLocal(); err != nil {
		return err
	}
	c.report(stored, results)
	return nil
}

func (c *Cmd) warnAboutStore(stored credstore.Stored) {
	if stored.KeychainUnreadable {
		c.warn("could not read the OS keychain; a login may still be stored there")
	}
	if stored.Unreadable {
		c.warn("a stored login is unreadable, so its session cannot be ended; it may stay " +
			"active at the gateway until it expires")
	}
}

func (c *Cmd) revokeAll(ctx context.Context, logins []credstore.Credential) []outcome {
	results := make([]outcome, 0, len(logins))
	for _, cred := range logins {
		message, err := c.revoke(ctx, cred)
		results = append(results, outcome{
			gateway: gatewayLabel(cred.GatewayURL), message: message, err: err,
		})
	}
	return results
}

const invalidGatewayLabel = "stored login with an invalid gateway URL"

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// gatewayLabel names the gateway of a stored login for output. It shows a
// scheme, a host and a port only after each has been checked, so nothing else a
// stored URL can carry (credentials, query values, text after the host) reaches
// the terminal. Anything that does not check out gets a fixed label.
func gatewayLabel(stored string) string {
	base, err := platformclient.NormalizeURL(stored)
	if err != nil {
		return invalidGatewayLabel
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return invalidGatewayLabel
	}
	host, ok := labelHost(parsed.Hostname())
	if !ok || !validPort(parsed.Port()) {
		return invalidGatewayLabel
	}
	if parsed.Port() != "" {
		host = net.JoinHostPort(strings.Trim(host, "[]"), parsed.Port())
	}
	return parsed.Scheme + "://" + host
}

// labelHost returns a host name or IP literal that is safe to print, with an
// IPv6 literal in brackets.
func labelHost(host string) (string, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", false
		}
		if addr.Is6() {
			return "[" + addr.String() + "]", true
		}
		return addr.String(), true
	}
	return host, hostnamePattern.MatchString(host)
}

func validPort(port string) bool {
	if port == "" {
		return true
	}
	if len(port) > 5 {
		return false
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// revokeFailure returns an error when any login could not be ended. A lone
// login keeps the short message. Several name the gateway of each failure.
func revokeFailure(results []outcome) error {
	var failed []error
	for _, r := range results {
		if r.err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", r.gateway, r.err))
		}
	}
	switch {
	case len(failed) == 0:
		return nil
	case len(results) == 1:
		return fmt.Errorf(
			"could not end the session; the stored login was kept, run devsy logout again: %w",
			results[0].err)
	}
	return fmt.Errorf(
		"could not end %d of %d sessions; the stored logins were kept, run devsy logout again: %w",
		len(failed), len(results), errors.Join(failed...))
}

// report prints what happened once the local logins are gone.
func (c *Cmd) report(stored credstore.Stored, results []outcome) {
	switch {
	case len(results) == 1:
		_, _ = fmt.Fprintln(c.Out, results[0].message)
	case len(results) > 1:
		for _, r := range results {
			_, _ = fmt.Fprintf(c.Out, "%s: %s\n", r.gateway, r.message)
		}
	case stored.Unreadable:
		_, _ = fmt.Fprintln(c.Out, "Removed the unreadable stored login.")
	default:
		_, _ = fmt.Fprintln(c.Out, "Not logged in.")
	}
}

func (c *Cmd) revoke(ctx context.Context, cred credstore.Credential) (string, error) {
	if cred.Expired(c.Now()) {
		return "Removed the stored login; it looks expired, so the gateway was not contacted.", nil
	}
	baseURL, err := platformclient.NormalizeURL(cred.GatewayURL)
	if err != nil {
		c.warn("the stored gateway URL is not valid, so the gateway was not contacted; the " +
			"session may stay active there until it expires")
		return "Removed the stored login.", nil
	}
	err = platformclient.New(baseURL, c.HTTPClient).Logout(ctx, cred.Token)
	switch {
	case err == nil:
		return "Logged out.", nil
	case platformclient.IsUnauthorized(err):
		return "Already logged out: the gateway no longer knows this session.", nil
	}
	return "", gatewayerr.Explain(err)
}

// deleteLocal removes the stored logins. A keychain that cannot confirm the
// removal is a warning, because the file is already gone.
func (c *Cmd) deleteLocal() error {
	err := c.Store.Delete()
	switch {
	case err == nil:
		return nil
	case onlyUnconfirmed(err):
		c.warn("could not confirm removal from the OS keychain; a login may still be " +
			"stored there. Unlock the keychain and run devsy logout again")
		return nil
	}
	return fmt.Errorf("removing the stored login: %w", err)
}

// onlyUnconfirmed reports whether every error in err is ErrUnconfirmed.
func onlyUnconfirmed(err error) bool {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return errors.Is(err, credstore.ErrUnconfirmed)
	}
	for _, inner := range joined.Unwrap() {
		if !errors.Is(inner, credstore.ErrUnconfirmed) {
			return false
		}
	}
	return true
}

func (c *Cmd) warn(text string) {
	_, _ = fmt.Fprintln(c.ErrOut, "warning:", text)
}
