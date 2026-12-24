// Package login implements `devsy login`, which signs in to a platform gateway
// and keeps the session token in the credential store.
package login

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/cmd/internal/gatewayerr"
	"github.com/devsy-org/devsy/internal/platformclient"
	"github.com/devsy-org/devsy/internal/platformclient/credstore"
	"github.com/spf13/cobra"
)

const revokeTimeout = 5 * time.Second

type credentialStore interface {
	Load() (credstore.Credential, error)
	Save(credstore.Credential) (string, error)
}

// Cmd holds the state of one `devsy login` run.
type Cmd struct {
	// Org selects an organization by ID or exact name. Empty means: use the
	// only organization, or store none.
	Org string

	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer

	// HTTPClient is optional. Nil selects the platform client default.
	HTTPClient *http.Client
	Store      credentialStore

	// readSecret reads one line without echo. Nil reads a plain line from In.
	readSecret func() (string, error)
	reader     *bufio.Reader
}

// NewLoginCmd creates the `devsy login` command.
func NewLoginCmd() *cobra.Command {
	c := &Cmd{Store: credstore.New()}
	loginCmd := &cobra.Command{
		Use:   "login GATEWAY_URL",
		Short: "Log in to a Devsy platform gateway",
		Long: "Log in to a Devsy platform gateway with your email and password.\n\n" +
			"Accounts come by invite. This command does not create an account.\n\n" +
			"The session token is kept in the OS keychain, or in a file with mode 0600 " +
			"when no keychain works. The session lasts 24 hours. Your password is " +
			"never stored. Logging in again ends the session of the previous login. " +
			"Run devsy logout to end the session.",
		Example: `  devsy login https://gateway.example.com
  devsy login https://gateway.example.com --org "Acme Labs"`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			c.In = cobraCmd.InOrStdin()
			c.Out = cobraCmd.OutOrStdout()
			c.ErrOut = cobraCmd.ErrOrStderr()
			c.useTerminalInput()
			return c.Run(cobraCmd.Context(), args[0])
		},
	}
	loginCmd.Flags().StringVar(&c.Org, "org", "", "Organization ID or name to use")
	return loginCmd
}

// Run signs in and saves the login. Nothing is saved unless the organization
// resolves. When anything after the sign-in fails, the new session is ended, so
// no session is left that nothing holds a token for. Once the new login is
// settled, the session of the stored login it replaces is ended before it is
// overwritten.
func (c *Cmd) Run(ctx context.Context, gatewayURL string) error {
	baseURL, err := platformclient.NormalizeURL(gatewayURL)
	if err != nil {
		return err
	}
	c.reader = bufio.NewReader(c.In)
	email, password, err := c.promptCredentials()
	if err != nil {
		return err
	}
	client := platformclient.New(baseURL, c.HTTPClient)
	// Installed after the prompts so Ctrl-C at a prompt still ends the process.
	// From here a signal cancels the requests and the new session is ended.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := client.Login(ctx, email, password)
	if err != nil {
		return loginError(err)
	}
	choice, err := c.chooseOrg(ctx, client, session.Token)
	if err == nil {
		c.endPreviousSession(ctx, session)
		err = c.save(baseURL, session, choice.selected)
	}
	if err != nil {
		// Without the handler a second Ctrl-C ends the process while the session is revoked.
		stop()
		c.endSession(ctx, client, session)
		return err
	}
	c.report(email, session, choice)
	return nil
}

// loginError describes a failed sign-in without any text from the gateway.
func loginError(err error) error {
	if platformclient.IsUnauthorized(err) {
		return fmt.Errorf(
			"logging in: the gateway did not accept that email and password (%w)",
			gatewayerr.Explain(err))
	}
	return fmt.Errorf("logging in: %w", gatewayerr.Explain(err))
}

func (c *Cmd) save(baseURL string, session platformclient.Session, org *platformclient.Org) error {
	cred := credstore.Credential{
		GatewayURL: credstore.NewGatewayURL(baseURL),
		Token:      credstore.NewSecret(session.Token),
		ExpiresAt:  session.ExpiresAt,
		UserID:     session.UserID,
	}
	if org != nil {
		cred.OrgID = org.ID
	}
	warning, err := c.Store.Save(cred)
	if err != nil {
		return fmt.Errorf("saving login: %w", err)
	}
	if warning != "" {
		_, _ = fmt.Fprintln(c.ErrOut, "warning:", warning)
	}
	return nil
}

// endSession ends a session that login will not keep. A failure is only a
// warning, because the session expires by itself.
func (c *Cmd) endSession(
	ctx context.Context,
	client *platformclient.Client,
	s platformclient.Session,
) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	if err := client.Logout(ctx, s.Token); err != nil && !platformclient.IsUnauthorized(err) {
		_, _ = fmt.Fprintf(c.ErrOut,
			"warning: could not end the new gateway session; it expires at %s\n",
			s.ExpiresAt.UTC().Format(time.RFC3339))
	}
}

// endPreviousSession ends the session of the login that the new one replaces.
// It runs only after the new login and its organization are settled, so a
// failed login leaves the old one alone. A failure is only a warning, because
// that session expires by itself. The warning never carries the old token.
func (c *Cmd) endPreviousSession(ctx context.Context, current platformclient.Session) {
	previous, err := c.Store.Load()
	if err != nil {
		c.warnIfKeychainUnreadable(err)
		return
	}
	if previous.Token.Equal(credstore.NewSecret(current.Token)) || previous.Expired(time.Now()) {
		return
	}
	err = c.revokePrevious(ctx, previous)
	if err != nil && !platformclient.IsUnauthorized(err) {
		_, _ = fmt.Fprintf(c.ErrOut,
			"warning: could not end the previous gateway session; it expires at %s\n",
			previous.ExpiresAt.UTC().Format(time.RFC3339))
	}
}

// warnIfKeychainUnreadable tells the user that a login may sit in a keychain
// that could not be read. The login goes on with the file fallback.
func (c *Cmd) warnIfKeychainUnreadable(err error) {
	if errors.Is(err, credstore.ErrKeychainUnreadable) {
		_, _ = fmt.Fprintln(c.ErrOut, "warning:", credstore.KeychainUnreadableWarning)
	}
}

func (c *Cmd) revokePrevious(ctx context.Context, previous credstore.Credential) error {
	baseURL, err := platformclient.NormalizeURL(previous.GatewayURL.Reveal())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	return platformclient.New(baseURL, c.HTTPClient).Logout(ctx, previous.Token.Reveal())
}

func (c *Cmd) report(email string, session platformclient.Session, choice orgChoice) {
	_, _ = fmt.Fprintf(c.Out, "Logged in as %s\n", platformclient.Printable(email))
	switch {
	case choice.selected != nil:
		_, _ = fmt.Fprintf(
			c.Out,
			"Organization: %s\n",
			platformclient.Printable(choice.selected.Name),
		)
	case len(choice.orgs) == 0:
		_, _ = fmt.Fprintln(c.Out, "Your account belongs to no organizations yet.")
	default:
		c.listOrgs(choice.orgs)
	}
	_, _ = fmt.Fprintf(
		c.Out,
		"Session expires at %s\n",
		session.ExpiresAt.UTC().Format(time.RFC3339),
	)
}

func (c *Cmd) listOrgs(orgs []platformclient.Org) {
	_, _ = fmt.Fprintln(c.Out, "You belong to several organizations; pass --org to choose one:")
	for _, org := range orgs {
		_, _ = fmt.Fprintf(c.Out, "  %s (id %s, role %s)\n",
			platformclient.Printable(org.Name), platformclient.Printable(org.ID),
			platformclient.Printable(org.Role))
	}
}

func (c *Cmd) promptCredentials() (email, password string, err error) {
	email, err = c.promptLine("Email: ")
	if err != nil {
		return "", "", fmt.Errorf("reading email: %w", err)
	}
	if email == "" {
		return "", "", errors.New("email is required")
	}
	password, err = c.promptPassword("Password: ")
	if err != nil {
		return "", "", fmt.Errorf("reading password: %w", err)
	}
	if password == "" {
		return "", "", errors.New("password is required")
	}
	return email, password, nil
}

func (c *Cmd) promptLine(label string) (string, error) {
	_, _ = fmt.Fprint(c.ErrOut, label)
	line, err := c.readLine()
	return strings.TrimSpace(line), err
}

func (c *Cmd) promptPassword(label string) (string, error) {
	_, _ = fmt.Fprint(c.ErrOut, label)
	if c.readSecret == nil {
		line, err := c.readLine()
		return strings.TrimRight(line, "\r\n"), err
	}
	secret, err := c.readSecret()
	_, _ = fmt.Fprintln(c.ErrOut)
	return secret, err
}

func (c *Cmd) readLine() (string, error) {
	line, err := c.reader.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return "", err
	}
	return line, nil
}
