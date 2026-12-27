package up

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/devsy-org/devsy/internal/trust"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
)

var canAskForTrust = func() bool {
	return terminal.IsTerminalIn && terminal.IsTerminal(os.Stderr)
}

func (cmd *UpCmd) prepareTrust(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if cmd.Trust {
		return trustSource(client)
	}
	if cmd.HostTrust != "" {
		return nil
	}
	always := devsyConfig.ContextOption(config.ContextOptionWorkspaceTrust) == trust.Always
	if cmd.RequireTrust || (!always && canAskForTrust()) {
		cmd.HostTrust = trust.Ask
	}
	return nil
}

func blockSource(key string) error {
	store, err := trust.Open()
	if err != nil {
		return err
	}
	return store.Block(key)
}

func trustSource(client client2.BaseWorkspaceClient) error {
	key := trust.Key(client.WorkspaceConfig().Source)
	if key == "" {
		return nil
	}
	store, err := trust.Open()
	if err != nil {
		return err
	}
	return store.Add(key)
}

func (cmd *UpCmd) askToTrust(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	result *config2.Result,
) error {
	source := trust.Key(client.WorkspaceConfig().Source)
	if err := blockSource(source); err != nil {
		return fmt.Errorf("record that the source is not trusted: %w", err)
	}
	if cmd.RequireTrust {
		return untrustedError(
			source,
			result,
			"Devsy stopped before doing that. Ask the user to run "+
				trustCommand(source)+" if they trust this source.",
		)
	}
	hint := "Devsy stopped before doing that. If you trust this source, run " +
		trustCommand(source) + ", or pass " + names.Flag(names.Trust) + "."
	if !canAskForTrust() {
		return untrustedError(source, result, hint)
	}
	trusted, err := confirmTrust(ctx, os.Stdin, os.Stderr, trustQuestion{
		source: source, settings: result.UntrustedSettings,
	})
	if err != nil {
		return err
	}
	if !trusted {
		return untrustedError(source, result, hint)
	}
	return trustSource(client)
}

func (cmd *UpCmd) dispatchTrusted(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*config2.Result, error) {
	if err := cmd.prepareTrust(devsyConfig, client); err != nil {
		return nil, err
	}
	result, err := cmd.dispatchClient(ctx, devsyConfig, client)
	if cmd.refusedHostAccess(result) {
		return result, errors.Join(err, blockUntrusted(client))
	}
	if result == nil || len(result.UntrustedSettings) == 0 {
		return result, err
	}
	if trustErr := cmd.askToTrust(ctx, client, result); trustErr != nil {
		cmd.trustRefused = true
		return nil, errors.Join(trustErr, cmd.removeRefused(ctx, client))
	}
	return cmd.dispatchClient(ctx, devsyConfig, client)
}

func (cmd *UpCmd) askBeforeDetach(devsyConfig *config.Config, args []string) error {
	if cmd.Trust || cmd.RestrictHostAccess || !canAskForTrust() {
		return nil
	}
	ctx, cancel := WithSignals(context.Background())
	defer cancel()
	client, err := cmd.prepareClient(ctx, devsyConfig, args)
	if err != nil {
		return fmt.Errorf("prepare workspace client: %w", err)
	}
	needed, err := cmd.needsTrustCheck(devsyConfig, client)
	if err != nil || !needed {
		return err
	}
	cmd.workerRequiresTrust = true
	cmd.TrustCheckOnly = true
	defer func() { cmd.TrustCheckOnly = false }()
	return cmd.checkTrustOnly(ctx, devsyConfig, client)
}

func (cmd *UpCmd) checkTrustOnly(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if err := client.Lock(ctx); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	defer client.Unlock()
	result, err := cmd.dispatchTrusted(ctx, devsyConfig, client)
	return validateUpResult(result, err)
}

func (cmd *UpCmd) needsTrustCheck(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (bool, error) {
	local, ok := client.(client2.WorkspaceClient)
	if !ok || !local.AgentLocal() {
		return false, nil
	}
	if err := cmd.prepareTrust(devsyConfig, client); err != nil {
		return false, err
	}
	setting := devsyConfig.ContextOption(config.ContextOptionWorkspaceTrust)
	return trust.Mode(cmd.HostTrust, setting, client.WorkspaceConfig().Source) != "", nil
}

func (cmd *UpCmd) refusedHostAccess(result *config2.Result) bool {
	return cmd.RestrictHostAccess && result != nil &&
		strings.Contains(result.Error, restricted.ErrHostAccess.Error())
}

func blockUntrusted(client client2.BaseWorkspaceClient) error {
	store, err := trust.Open()
	if err != nil {
		return err
	}
	key := trust.Key(client.WorkspaceConfig().Source)
	trusted, err := store.Contains(key)
	if err != nil || trusted {
		return err
	}
	return store.Block(key)
}

func (cmd *UpCmd) removeRefused(ctx context.Context, client client2.BaseWorkspaceClient) error {
	if !cmd.trustRefused || !cmd.createdWorkspace {
		return nil
	}
	if err := deleteAfterFailedUp(context.WithoutCancel(ctx), client); err != nil {
		return fmt.Errorf("remove the workspace that was not trusted: %w", err)
	}
	return nil
}

func trustCommand(source string) string {
	return "`devsy trust add " + shellescape.Quote(source) + "`"
}

func untrustedError(source string, result *config2.Result, hint string) error {
	cause := &trust.UntrustedError{Settings: result.UntrustedSettings}
	return &clierr.CLIError{
		Code:    clierr.CodeWorkspaceUntrusted,
		Message: cause.Error() + ". " + hint,
		Context: map[string]string{
			"source":   source,
			"settings": strings.Join(result.UntrustedSettings, "\n"),
		},
	}
}

type trustQuestion struct {
	source   string
	settings []string
}

func confirmTrust(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	question trustQuestion,
) (bool, error) {
	_, _ = fmt.Fprintf(out, "\n%s is not trusted yet. It wants to:\n", question.source)
	for _, setting := range question.settings {
		_, _ = fmt.Fprintf(out, "  - %s\n", printable(setting))
	}
	_, _ = fmt.Fprint(out, "Only continue if you trust its authors. Trust and remember it? [y/N] ")

	answers := make(chan string, 1)
	failures := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			failures <- err
			return
		}
		answers <- line
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case err := <-failures:
		return false, err
	case line := <-answers:
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes", nil
	}
}

func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text)
}
