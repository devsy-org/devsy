package inworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gitcredentials"
	devsyhttp "github.com/devsy-org/devsy/internal/http"
	"github.com/spf13/cobra"
)

// GitCredentialsCmd holds the cmd flags.
type GitCredentialsCmd struct {
	*flags.GlobalFlags

	Port int
}

// NewGitCredentialsCmd creates a new command.
func NewGitCredentialsCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &GitCredentialsCmd{
		GlobalFlags: flags,
	}
	gitCredentialsCmd := &cobra.Command{
		Use:   "git-credentials",
		Short: "Retrieves git-credentials from the local machine",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
	}
	cliflags.Add(
		gitCredentialsCmd,
		cliflags.Int(&cmd.Port, names.Port, 0, "If specified, will use the given port"),
	)
	return gitCredentialsCmd
}

func (cmd *GitCredentialsCmd) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return nil
	} else if args[0] != "get" {
		return nil
	}

	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}

	credentialsReq := gitcredentials.ParseCredentials(string(raw))
	var credentials *gitcredentials.GitCredentials
	if cmd.Port != 0 {
		credentials = getCredentialsFromLocalMachine(&credentialsReq, cmd.Port)
	}

	if credentials == nil {
		return nil
	}

	// git's credential helper protocol reads the response from stdout verbatim.
	_, _ = os.Stdout.WriteString(credentials.Encode())
	return nil
}

func getCredentialsFromLocalMachine(
	credentials *gitcredentials.GitCredentials,
	port int,
) *gitcredentials.GitCredentials {
	credentials, credentialsErr := doRequest(
		devsyhttp.GetHTTPClient(),
		credentials,
		"http://localhost:"+strconv.Itoa(port)+"/git-credentials",
	)
	if credentialsErr != nil {
		// #nosec G302 -- TODO Consider using a more secure permission setting and ownership if needed.
		file, err := os.OpenFile(
			"/tmp/git-credentials-error.log",
			os.O_APPEND|os.O_CREATE|os.O_WRONLY,
			0o644,
		)
		if err != nil {
			return nil
		}
		defer func() { _ = file.Close() }()

		_, _ = fmt.Fprintf(file, "get credentials from local machine: %v\n", credentialsErr)
		return nil
	}

	return credentials
}

func doRequest(
	httpClient *http.Client,
	credentials *gitcredentials.GitCredentials,
	url string,
) (*gitcredentials.GitCredentials, error) {
	rawJSON, err := json.Marshal(credentials) //nolint:gosec // credential protocol payload
	if err != nil {
		return nil, fmt.Errorf("error marshalling credentials: %w", err)
	}

	response, err := httpClient.Post(url, "application/json", bytes.NewReader(rawJSON))
	if err != nil {
		return nil, fmt.Errorf("error retrieving credentials from credentials server: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading credentials: %w", err)
	}

	// has the request succeeded?
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"error reading credentials (%d): %s",
			response.StatusCode,
			string(raw),
		)
	}

	credentials = &gitcredentials.GitCredentials{}
	err = json.Unmarshal(raw, credentials)
	if err != nil {
		return nil, fmt.Errorf("error decoding credentials: %w", err)
	}

	return credentials, nil
}
