// Package logout implements `devsy logout`, which ends every gateway session
// the store holds and removes the stored logins.
package logout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/devsy-org/devsy/cmd/internal/gatewayerr"
	"github.com/devsy-org/devsy/internal/platformclient"
	"github.com/devsy-org/devsy/internal/platformclient/credstore"
	"github.com/spf13/cobra"
)

type credentialStore interface {
	LoadAll() credstore.Stored
	Delete() error
}

// Cmd holds the state of one `devsy logout` run.
type Cmd struct {
	// Local removes the stored logins without calling the gateway.
	Local bool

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
	return newLogoutCmd(&Cmd{Store: credstore.New(), Now: time.Now})
}

func newLogoutCmd(c *Cmd) *cobra.Command {
	logoutCmd := &cobra.Command{
		Use:   "logout",
		Short: "Log out of the Devsy platform gateway",
		Long: "End every gateway session the credential store holds and remove the " +
			"stored logins.\n\n" +
			"A login that the gateway already ended or that has expired is removed " +
			"without an error. If the gateway cannot be reached or asks you to wait, " +
			"the stored logins are kept so you can run the command again.\n\n" +
			"--local removes the stored credential without contacting the gateway. " +
			"The server sessions are not ended and may stay valid until they expire, up to " +
			"24 hours. Use it when the gateway is unreachable or gone.",
		Example: `  devsy logout
  devsy logout --local`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			c.Out = cobraCmd.OutOrStdout()
			c.ErrOut = cobraCmd.ErrOrStderr()
			return c.Run(cobraCmd.Context())
		},
	}
	logoutCmd.Flags().BoolVar(&c.Local, "local", false,
		"Remove the stored logins without contacting the gateway")
	return logoutCmd
}

// Run ends every stored session and then deletes the stored logins. Every
// readable login is tried even when one fails, and nothing is deleted unless
// all of them are settled. Delete runs even when no login can be read, because
// a token may sit in a keychain that is locked.
func (c *Cmd) Run(ctx context.Context) error {
	if c.Local {
		return c.runLocal()
	}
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

// runLocal removes the stored logins and never contacts the gateway, so it
// works with no network and with a gateway that is gone.
func (c *Cmd) runLocal() error {
	stored := c.Store.LoadAll()
	c.warnAboutStore(stored)
	if err := c.deleteLocal(); err != nil {
		return err
	}
	switch {
	case len(stored.Logins) > 0 || stored.Unreadable:
		_, _ = fmt.Fprintln(c.Out, localMessage(len(stored.Logins)))
	case stored.KeychainUnreadable:
		_, _ = fmt.Fprintln(c.Out, "No stored login found. The OS keychain could not be read.")
	default:
		_, _ = fmt.Fprintln(c.Out, "Not logged in.")
	}
	return nil
}

func localMessage(logins int) string {
	if logins > 1 {
		return "Removed the stored logins without contacting the gateway.\n" +
			"The server sessions were not ended and may stay valid until they expire " +
			"(up to 24 hours)."
	}
	return "Removed the stored login without contacting the gateway.\n" +
		"The server session was not ended and may stay valid until it expires " +
		"(up to 24 hours)."
}

func (c *Cmd) warnAboutStore(stored credstore.Stored) {
	if stored.KeychainUnreadable {
		c.warn(credstore.KeychainUnreadableWarning)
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
			gateway: cred.GatewayURL.String(), message: message, err: err,
		})
	}
	return results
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
	baseURL, err := platformclient.NormalizeURL(cred.GatewayURL.Reveal())
	if err != nil {
		c.warn("the stored gateway URL is not valid, so the gateway was not contacted; the " +
			"session may stay active there until it expires")
		return "Removed the stored login.", nil
	}
	err = platformclient.New(baseURL, c.HTTPClient).Logout(ctx, cred.Token.Reveal())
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
