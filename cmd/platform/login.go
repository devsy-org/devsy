package platform

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/blang/semver/v4"
	platformflags "github.com/devsy-org/devsy/cmd/platform/flags"
	providercmd "github.com/devsy-org/devsy/cmd/provider"
	"github.com/devsy-org/devsy/pkg/config"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	devsyhttp "github.com/devsy-org/devsy/pkg/http"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	versionpkg "github.com/devsy-org/devsy/pkg/version"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
)

const PROVIDER_BINARY = "PRO_PROVIDER"

// LoginCmd holds the login cmd flags.
type LoginCmd struct {
	platformflags.GlobalFlags

	AccessKey      string
	Provider       string
	Version        string
	ProviderSource string

	Options []string

	Login        bool
	Use          bool
	ForceBrowser bool
	Insecure     bool
}

// NewLoginCmd creates a new command.
func NewLoginCmd(flags *platformflags.GlobalFlags) *cobra.Command {
	cmd := &LoginCmd{
		GlobalFlags: *flags,
	}
	loginCmd := &cobra.Command{
		Use:   "login HOST",
		Short: "Log into a Devsy Platform instance",
		Args:  cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args[0])
		},
	}

	cliflags.Add(
		loginCmd,
		cliflags.String(
			&cmd.AccessKey,
			names.AccessKey,
			"",
			"If defined will use the given access key to login",
		),
		cliflags.Bool(
			&cmd.Login,
			names.Login,
			true,
			"If enabled will automatically try to log into Devsy Platform",
		),
		cliflags.Bool(
			&cmd.Use,
			names.Use,
			true,
			"If enabled will automatically activate the provider",
		),
		cliflags.String(
			&cmd.Provider,
			names.Provider,
			"",
			"Optional name how the Devsy Platform provider will be named",
		),
		cliflags.String(
			&cmd.Version,
			names.Version,
			"",
			"The version to use for the Devsy provider",
		),
		cliflags.StringArray(&cmd.Options, names.Option, []string{}, "Provider option in the form KEY=VALUE").
			Shorthand("o"),
		cliflags.Bool(&cmd.ForceBrowser, names.ForceBrowser, false, "Force login through browser"),
		insecureFlag(&cmd.Insecure),
		cliflags.String(
			&cmd.ProviderSource,
			names.ProviderSource,
			"",
			"The source of the provider",
		),
	)
	_ = loginCmd.Flags().MarkHidden(names.ProviderSource)
	return loginCmd
}

// insecureFlag is the opt-in to skip TLS certificate verification.
func insecureFlag(target *bool) *cliflags.BoolFlag {
	return cliflags.Bool(
		target,
		names.Insecure,
		false,
		"Skip TLS certificate verification, for Devsy Platform instances with a self-signed "+
			"certificate (also set by DEVSY_INSECURE_TLS=true)",
	)
}

func (cmd *LoginCmd) Run(ctx context.Context, fullURL string) error {
	fullURL, err := cmd.normalizeURL(fullURL)
	if err != nil {
		return err
	}

	devsyConfig, err := cmd.prepareProvider(ctx, fullURL)
	if err != nil {
		return err
	}

	return cmd.loginAndConfigure(ctx, devsyConfig, fullURL)
}

// prepareProvider applies the login-related config changes.
// The interactive browser login itself runs unlocked.
func (cmd *LoginCmd) prepareProvider(ctx context.Context, fullURL string) (*config.Config, error) {
	initial, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, err
	}
	parsedURL, err := url.Parse(fullURL)
	if err != nil {
		return nil, fmt.Errorf("invalid url %s: %w", fullURL, err)
	}
	loginLock, err := provider.GetPlatformInstanceOperationLock(
		initial.DefaultContext,
		parsedURL.Host,
	)
	if err != nil {
		return nil, fmt.Errorf("get Platform login lock: %w", err)
	}
	if err := loginLock.Lock(); err != nil {
		return nil, fmt.Errorf("acquire Platform login lock: %w", err)
	}
	defer func() { _ = loginLock.Unlock() }()

	for {
		devsyConfig, done, err := cmd.configureOnce(ctx, fullURL, initial)
		if done {
			return devsyConfig, err
		}
	}
}

// configureOnce reports done=false when the provider changed while waiting
// for its operation lock and resolution must be retried.
func (cmd *LoginCmd) configureOnce(
	ctx context.Context,
	fullURL string,
	initial *config.Config,
) (*config.Config, bool, error) {
	devsyConfig, currentInstance, resolveErr := cmd.resolveInstance(
		fullURL,
		initial.DefaultContext,
	)
	if resolveErr != nil || currentInstance != nil {
		return devsyConfig, true, resolveErr
	}
	providerName := cmd.Provider
	opLock, lockErr := lockProvider(devsyConfig.DefaultContext, providerName)
	if lockErr != nil {
		return nil, true, lockErr
	}

	devsyConfig, currentInstance, resolveErr = cmd.resolveInstance(
		fullURL,
		initial.DefaultContext,
	)
	settled := resolveErr != nil || currentInstance != nil
	if settled || cmd.Provider != providerName {
		_ = opLock.Unlock()
		if settled {
			return devsyConfig, true, resolveErr
		}
		return nil, false, nil
	}
	configured, configureErr := cmd.ensureProvider(ctx, devsyConfig, nil, fullURL)
	_ = opLock.Unlock()
	return configured, true, configureErr
}

func (cmd *LoginCmd) normalizeURL(fullURL string) (string, error) {
	if strings.HasPrefix(fullURL, "http://") {
		return "", fmt.Errorf("http is not supported for Devsy Platform, use https:// instead")
	}
	if !strings.HasPrefix(fullURL, "https://") {
		return "https://" + fullURL, nil
	}
	if cmd.Provider != "" && len(cmd.Provider) > 32 {
		return "", fmt.Errorf("cannot use a provider name greater than 32 characters")
	}
	return fullURL, nil
}

func (cmd *LoginCmd) resolveInstance(
	fullURL string,
	contextName string,
) (*config.Config, *provider.PlatformInstance, error) {
	parsedURL, err := url.Parse(fullURL)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid url %s: %w", fullURL, err)
	}
	host := parsedURL.Host

	devsyConfig, err := config.LoadConfig(contextName, cmd.Provider)
	if err != nil {
		return nil, nil, err
	}

	platformInstances, err := workspace.ListPlatformInstances(devsyConfig)
	if err != nil {
		return nil, nil, err
	}

	currentInstance, err := findInstance(platformInstances, host)
	if err != nil {
		return nil, nil, err
	}
	if currentInstance != nil {
		cmd.Provider = currentInstance.Provider
		return devsyConfig, currentInstance, nil
	}

	if err := cmd.resolveNewProviderName(devsyConfig, host); err != nil {
		return nil, nil, err
	}

	return devsyConfig, nil, nil
}

func findInstance(
	instances []*provider.PlatformInstance,
	host string,
) (*provider.PlatformInstance, error) {
	instanceID := provider.ToPlatformInstanceID(host)
	for _, inst := range instances {
		if strings.EqualFold(inst.Host, host) {
			return inst, nil
		}
		if provider.ToPlatformInstanceID(inst.Host) == instanceID {
			return nil, fmt.Errorf(
				"platform instance host %q conflicts with existing host %q after normalization",
				host,
				inst.Host,
			)
		}
	}
	return nil, nil
}

func (cmd *LoginCmd) resolveNewProviderName(devsyConfig *config.Config, host string) error {
	if cmd.Provider == "" {
		cmd.Provider = config.PlatformReleaseName
	}
	cmd.Provider = provider.ToPlatformInstanceID(cmd.Provider)

	providers, err := workspace.LoadAllProviders(devsyConfig)
	if err != nil {
		return fmt.Errorf("load providers: %w", err)
	}

	if providers[cmd.Provider] != nil {
		cmd.Provider = provider.ToPlatformInstanceID(config.BinaryName + "-" + host)
		if providers[cmd.Provider] != nil {
			return fmt.Errorf(
				"provider %s already exists, choose a different name via --provider",
				cmd.Provider,
			)
		}
	}

	return nil
}

func (cmd *LoginCmd) ensureProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	currentInstance *provider.PlatformInstance,
	fullURL string,
) (*config.Config, error) {
	if currentInstance != nil {
		return devsyConfig, nil
	}

	parsedURL, _ := url.Parse(fullURL)
	instance := &provider.PlatformInstance{
		Provider:          cmd.Provider,
		Host:              parsedURL.Host,
		CreationTimestamp: types.Now(),
	}

	if err := cmd.addProviderByVersion(ctx, devsyConfig, fullURL); err != nil {
		return nil, err
	}

	if err := provider.SavePlatformInstanceConfig(
		devsyConfig.DefaultContext,
		instance,
	); err != nil {
		return nil, err
	}

	return config.LoadConfig(devsyConfig.DefaultContext, cmd.Provider)
}

func (cmd *LoginCmd) addProviderByVersion(
	ctx context.Context,
	devsyConfig *config.Config,
	fullURL string,
) error {
	remoteVersion, err := platform.GetDevsyVersion(fullURL, cmd.Insecure)
	if err != nil {
		return err
	}

	rv, err := semver.Parse(strings.TrimPrefix(remoteVersion, "v"))
	if err != nil {
		return fmt.Errorf("invalid version %s: %w", remoteVersion, err)
	}

	if rv.LT(semver.Version{Major: 0, Minor: 6, Patch: 999}) &&
		remoteVersion != versionpkg.DevVersion {
		log.Debug("remote version < 0.7.0, installing proxy provider")
		return cmd.addDevsyProvider(ctx, devsyConfig, fullURL)
	}

	_, err = workspace.AddProvider(ctx, devsyConfig, cmd.Provider, "pro")
	return err
}

func (cmd *LoginCmd) loginAndConfigure(
	ctx context.Context,
	devsyConfig *config.Config,
	fullURL string,
) error {
	providerConfig, err := provider.LoadProviderConfig(devsyConfig.DefaultContext, cmd.Provider)
	if err != nil {
		return err
	}

	if cmd.Login {
		err = login(ctx, devsyConfig, loginRequest{
			URL:          fullURL,
			ProviderName: cmd.Provider,
			AccessKey:    cmd.AccessKey,
			ForceBrowser: cmd.ForceBrowser,
			Insecure:     cmd.Insecure,
		})
		if err != nil {
			return err
		}
		log.Infof("logged into Devsy Platform instance: url=%s", fullURL)
	}

	if cmd.Use {
		if err := cmd.useProvider(ctx, devsyConfig, providerConfig.Name); err != nil {
			return err
		}
	}

	log.Info("configured Devsy Platform")
	return nil
}

func (cmd *LoginCmd) useProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName string,
) error {
	opLock, err := lockProvider(devsyConfig.DefaultContext, providerName)
	if err != nil {
		return err
	}
	defer func() { _ = opLock.Unlock() }()
	providerConfig, err := provider.LoadProviderConfig(
		devsyConfig.DefaultContext,
		cmd.Provider,
	)
	if err != nil {
		return fmt.Errorf("reload provider: %w", err)
	}

	// Post-login: preserve user values; resolver prunes anything stale.
	err = providercmd.ConfigureProvider(ctx, providercmd.ProviderOptionsConfig{
		Provider:    providerConfig,
		ContextName: devsyConfig.DefaultContext,
		UserOptions: cmd.Options,
	})
	if err != nil {
		return fmt.Errorf("configure provider: %w", err)
	}
	return nil
}

func lockProvider(contextName, providerName string) (*flock.Flock, error) {
	opLock, err := provider.GetProviderOperationLock(contextName, providerName)
	if err != nil {
		return nil, fmt.Errorf("get operation lock: %w", err)
	}
	if err := opLock.Lock(); err != nil {
		return nil, fmt.Errorf("acquire operation lock: %w", err)
	}
	return opLock, nil
}

func (cmd *LoginCmd) addDevsyProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	url string,
) error {
	// find out devsy version
	err := cmd.resolveProviderSource(url)
	if err != nil {
		return err
	}

	// add the provider
	log.Infof("Add Devsy Platform provider")

	// is development?
	if cmd.ProviderSource == config.RepoSlug+"@v0.0.0" {
		log.Debugf("Add development provider")
		_, err = workspace.AddProviderRaw(ctx, workspace.ProviderParams{
			DevsyConfig:  devsyConfig,
			ProviderName: cmd.Provider,
			Source:       &provider.ProviderSource{},
			Raw:          []byte(fallbackProvider),
		})
		if err != nil {
			return err
		}
	} else {
		_, err = workspace.AddProvider(ctx, devsyConfig, cmd.Provider, cmd.ProviderSource)
		if err != nil {
			return err
		}
	}

	return nil
}

func (cmd *LoginCmd) resolveProviderSource(url string) error {
	if cmd.ProviderSource != "" {
		return nil
	}
	if cmd.Version != "" {
		cmd.ProviderSource = config.RepoSlug + "@" + cmd.Version
		return nil
	}

	version, err := platform.GetDevsyVersion(url, cmd.Insecure)
	if err != nil {
		return fmt.Errorf("get version: %w", err)
	}
	cmd.ProviderSource = config.RepoSlug + "@" + version

	return nil
}

// loginRequest carries the inputs of login.
type loginRequest struct {
	URL              string
	ProviderName     string
	AccessKey        string
	SkipBrowserLogin bool
	ForceBrowser     bool
	Insecure         bool
}

func login(
	ctx context.Context,
	devsyConfig *config.Config,
	req loginRequest,
) error {
	url, providerName, accessKey := req.URL, req.ProviderName, req.AccessKey
	skipBrowserLogin, forceBrowser := req.SkipBrowserLogin, req.ForceBrowser
	configPath, err := platform.DevsyConfigPath(devsyConfig.DefaultContext, providerName)
	if err != nil {
		return err
	}
	loader, err := client.NewClientFromPath(configPath)
	if err != nil {
		return err
	}

	if !strings.HasPrefix(url, "http") {
		url = "https://" + url
	}

	insecure := req.Insecure || devsyhttp.InsecureTLSEnabled()
	if accessKey == "" {
		// Reuse the key and the explicit opt-in marker only. Older versions
		// stored insecure=true on every login, so that value alone is not an
		// opt-in to skip verification.
		accessKey = loader.Config().AccessKey
		insecure = insecure || loader.Config().SkipTLSVerify()
	}

	// log in
	url = strings.TrimSuffix(url, "/")
	if err := ctx.Err(); err != nil {
		return err
	}

	return performLogin(loginParams{
		loader:           loader,
		url:              url,
		accessKey:        accessKey,
		skipBrowserLogin: skipBrowserLogin,
		forceBrowser:     forceBrowser,
		insecure:         insecure,
	})
}

type loginParams struct {
	loader           client.Client
	url              string
	accessKey        string
	skipBrowserLogin bool
	forceBrowser     bool
	insecure         bool
}

func performLogin(params loginParams) error {
	if params.accessKey != "" && !params.forceBrowser {
		return params.loader.LoginWithAccessKey(params.url, params.accessKey, params.insecure, true)
	}
	if params.skipBrowserLogin {
		return fmt.Errorf("unable to login to devsy host")
	}

	return params.loader.Login(params.url, params.insecure)
}

var fallbackProvider = `name: devsy-pro
version: v0.0.0
icon: https://dl.devsy.sh/assets/devsy.svg
description: Devsy Pro
options:
  DEVSY_CONFIG:
    global: true
    hidden: true
    required: true
    default: "${PROVIDER_FOLDER}/devsy-config.json"
binaries:
  PRO_PROVIDER:
    - os: linux
      arch: amd64
      path: /usr/local/bin/devsy
    - os: linux
      arch: arm64
      path: /usr/local/bin/devsy
    - os: darwin
      arch: amd64
      path: /usr/local/bin/devsy
    - os: darwin
      arch: arm64
      path: /usr/local/bin/devsy
    - os: windows
      arch: amd64
      path: "C:\\Users\\pasca\\workspace\\devsy\\desktop\\src-tauri\\bin\\devsy-x86_64-pc-windows-msvc.exe"
exec:
  proxy:
    up: |-
      ${PRO_PROVIDER} platform provider up
    ssh: |-
      ${PRO_PROVIDER} platform provider ssh
    stop: |-
      ${PRO_PROVIDER} platform provider stop
    status: |-
      ${PRO_PROVIDER} platform provider status
    delete: |-
      ${PRO_PROVIDER} platform provider delete
    health: |-
      ${PRO_PROVIDER} platform provider health
    daemon:
      start: |-
        ${PRO_PROVIDER} platform provider daemon start
      status: |-
        ${PRO_PROVIDER} platform provider daemon status
    create:
      workspace: |-
        ${PRO_PROVIDER} platform provider create workspace
    get:
      workspace: |-
        ${PRO_PROVIDER} platform provider get workspace
      self: |-
        ${PRO_PROVIDER} platform provider get self
      version: |-
        ${PRO_PROVIDER} platform provider get version
    update:
      workspace: |-
        ${PRO_PROVIDER} platform provider update workspace
    watch:
      workspaces: |-
        ${PRO_PROVIDER} platform provider watch workspaces
    list:
      workspaces: |-
        ${PRO_PROVIDER} platform provider list workspaces
      projects: |-
        ${PRO_PROVIDER} platform provider list projects
      templates: |-
        ${PRO_PROVIDER} platform provider list templates
      clusters: |-
        ${PRO_PROVIDER} platform provider list clusters
`
