// Package logout implements `devsy logout`, which ends the gateway session and
// removes the stored login.
package logout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/devsy-org/devsy/cmd/internal/gatewayerr"
	"github.com/devsy-org/devsy/pkg/platformclient"
	"github.com/devsy-org/devsy/pkg/platformclient/credstore"
	"github.com/spf13/cobra"
)

type credentialStore interface {
	Load() (credstore.Credential, error)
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

// NewLogoutCmd creates the `devsy logout` command.
func NewLogoutCmd() *cobra.Command {
	c := &Cmd{Store: credstore.New(), Now: time.Now}
	return &cobra.Command{
		Use:   "logout",
		Short: "Log out of the Devsy platform gateway",
		Long: "End the gateway session and remove the stored login.\n\n" +
			"A login that the gateway already ended or that has expired is removed " +
			"without an error. If the gateway cannot be reached or asks you to wait, " +
			"the stored login is kept so you can run the command again.",
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			c.Out = cobraCmd.OutOrStdout()
			c.ErrOut = cobraCmd.ErrOrStderr()
			return c.Run(cobraCmd.Context())
		},
	}
}

// Run ends the session and deletes the stored login. Delete runs even when no
// login can be loaded, because a token may sit in a keychain that is locked.
func (c *Cmd) Run(ctx context.Context) error {
	cred, loadErr := c.Store.Load()
	message, err := c.endSession(ctx, cred, loadErr)
	if err != nil {
		return err
	}
	if err := c.deleteLocal(); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(c.Out, message)
	return nil
}

// endSession returns the message to print once the local login is gone. An
// error means the local login must stay.
func (c *Cmd) endSession(
	ctx context.Context,
	cred credstore.Credential,
	loadErr error,
) (string, error) {
	switch {
	case loadErr == nil:
		return c.revoke(ctx, cred)
	case errors.Is(loadErr, credstore.ErrKeychainUnreadable):
		c.warn("could not read the OS keychain; a login may still be stored there")
		return "Not logged in.", nil
	case errors.Is(loadErr, credstore.ErrNotLoggedIn):
		return "Not logged in.", nil
	default:
		c.warn("the stored login is unreadable and will be removed; the session may stay " +
			"active at the gateway until it expires")
		return "Removed the unreadable stored login.", nil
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
	return "", fmt.Errorf(
		"could not end the session; the stored login was kept, run devsy logout again: %w",
		gatewayerr.Explain(err))
}

// deleteLocal removes the stored login. A keychain that cannot confirm the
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
