package jetbrains

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/internal/extract"
	copy2 "github.com/devsy-org/devsy/internal/fscopy"
	devsyhttp "github.com/devsy-org/devsy/internal/http"
	"github.com/devsy-org/devsy/internal/ide"
	"github.com/devsy-org/devsy/internal/ide/internal/serverutil"
	devsyopen "github.com/devsy-org/devsy/internal/open"
	"github.com/devsy-org/devsy/pkg/command"
	config2 "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	VersionOption       = "VERSION"
	DownloadAmd64Option = "DOWNLOAD_AMD64"
	DownloadArm64Option = "DOWNLOAD_ARM64"

	versionOptionDescription       = "The version for the binary"
	versionOptionDefault           = "latest"
	downloadArm64OptionDescription = "The download url for the arm64 server binary"
	downloadAmd64OptionDescription = "The download url for the amd64 server binary"
)

func newProductOptions() ide.Options {
	return ide.Options{
		VersionOption: {
			Name:        VersionOption,
			Description: versionOptionDescription,
			Default:     versionOptionDefault,
		},
		DownloadArm64Option: {
			Name:        DownloadArm64Option,
			Description: downloadArm64OptionDescription,
		},
		DownloadAmd64Option: {
			Name:        DownloadAmd64Option,
			Description: downloadAmd64OptionDescription,
		},
	}
}

func getLatestDownloadURL(code, platform string) string {
	return fmt.Sprintf("https://download.jetbrains.com/product?code=%s&platform=%s", code, platform)
}

// downloadTemplates are fmt templates for a versioned download URL.
type downloadTemplates struct {
	amd64 string
	arm64 string
}

func getDownloadURLs(
	options ide.Options,
	values map[string]config2.OptionValue,
	productCode string,
	templates downloadTemplates,
) (amd64URL, arm64URL string) {
	version := options.GetValue(values, VersionOption)
	var amd64Download, arm64Download string
	if version == versionOptionDefault {
		amd64Download = getLatestDownloadURL(productCode, "linux")
		arm64Download = getLatestDownloadURL(productCode, "linuxARM64")
	} else {
		amd64Download = options.GetValue(values, DownloadAmd64Option)
		if amd64Download == "" {
			amd64Download = fmt.Sprintf(templates.amd64, version)
		}
		arm64Download = options.GetValue(values, DownloadArm64Option)
		if arm64Download == "" {
			arm64Download = fmt.Sprintf(templates.arm64, version)
		}
	}

	return amd64Download, arm64Download
}

type GenericOptions struct {
	ID          string
	DisplayName string

	DownloadAmd64 string
	DownloadArm64 string
}

func newGenericServer(
	userName string,
	options *GenericOptions,
) *GenericJetBrainsServer {
	return &GenericJetBrainsServer{
		userName: userName,
		options:  options,
	}
}

type GenericJetBrainsServer struct {
	userName string
	options  *GenericOptions
}

func (o *GenericJetBrainsServer) OpenGateway(workspaceFolder, sshHost string) error {
	log.Infof("Starting %s through JetBrains Gateway", o.options.DisplayName)
	err := devsyopen.Run(o.gatewayURL(workspaceFolder, sshHost))
	if err != nil {
		log.Debugf("Error opening jetbrains-gateway: %v", err)
		log.Errorf(
			"Seems like you don't have JetBrains Gateway installed on your computer. " +
				"Install JetBrains Gateway via https://www.jetbrains.com/remote-development/gateway/",
		)
		return err
	}
	return nil
}

func (o *GenericJetBrainsServer) GetVolume() string {
	return fmt.Sprintf("type=volume,src=devsy-%s,dst=%s", o.options.ID, o.getDownloadFolder())
}

func (o *GenericJetBrainsServer) Install(setupInfo *config.Result) error {
	log.Infof("setup backend: displayName=%s, id=%s", o.options.DisplayName, o.options.ID)
	baseFolder, err := serverutil.UserHome(o.userName)
	if err != nil {
		return err
	}
	targetLocation := o.getDirectory(baseFolder)

	_, err = os.Stat(targetLocation)
	if err == nil {
		log.Infof(
			"already installed skip install: displayName=%s, id=%s",
			o.options.DisplayName,
			o.options.ID,
		)
		return nil
	}

	log.Infof("downloading archive: displayName=%s, id=%s", o.options.DisplayName, o.options.ID)
	archivePath, err := o.download(o.getDownloadFolder())
	if err != nil {
		return err
	}

	log.Infof("extracting archive: displayName=%s, id=%s", o.options.DisplayName, o.options.ID)
	err = o.extractArchive(archivePath, targetLocation)
	if err != nil {
		return err
	}

	err = copy2.ChownR(path.Join(baseFolder, ".cache"), o.userName)
	if err != nil {
		return fmt.Errorf("chown: %w", err)
	}
	log.Infof("installed backend: displayName=%s, id=%s", o.options.DisplayName, o.options.ID)

	return o.installPlugins(setupInfo, targetLocation, baseFolder)
}

func (o *GenericJetBrainsServer) gatewayURL(workspaceFolder, sshHost string) string {
	return `jetbrains-gateway://connect#idePath=` + url.QueryEscape(
		o.getDirectory(path.Join("/", "home", o.userName)),
	) + `&projectPath=` + url.QueryEscape(
		workspaceFolder,
	) + `&host=` + url.QueryEscape(sshHost) + `&port=22&user=` + url.QueryEscape(
		o.userName,
	) + `&type=ssh&deploy=false`
}

func (o *GenericJetBrainsServer) getDownloadFolder() string {
	return filepath.Join(config2.ContainerDataDir, o.options.ID)
}

func (o *GenericJetBrainsServer) installPlugins(
	setupInfo *config.Result,
	targetLocation, baseFolder string,
) error {
	jetBrainsConfiguration := config.GetJetBrainsConfiguration(setupInfo.MergedConfig)
	plugins := jetBrainsConfiguration.Plugins

	// do not install plugins if there are no plugins to install
	if len(plugins) == 0 {
		return nil
	}

	log.Infof("installing JetBrains plugins: plugins=%v", plugins)

	installPluginsCommand := exec.CommandContext( //nolint:gosec // fixed JetBrains CLI with arguments built internally
		context.Background(),
		path.Join(targetLocation, "bin", "remote-dev-server.sh"),
		append(
			[]string{"installPlugins", "--give-consent-to-use-third-party-plugins"},
			plugins...)...,
	)

	// JetBrains IDE launcher uses HOME and possibly USER environment variables;
	// we are running with "HOME=/root" and USER unset,
	// so for the plugins to be installed for the correct user,
	// environment of the installPluginsCommand needs to be adjusted:
	installPluginsCommand.Env = append(os.Environ(), "USER="+o.userName, "HOME="+baseFolder)

	// JetBrains IDE launcher uses the user it runs as;
	// we are running as root,
	// so for the plugins to be installed for the correct user,
	// user the installPluginsCommand runs as needs to be adjusted:
	err := command.ForUser(installPluginsCommand, o.userName)
	if err != nil {
		return err
	}

	return runPluginInstaller(installPluginsCommand, plugins)
}

func runPluginInstaller(cmd *exec.Cmd, plugins []string) error {
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"failed to install JetBrains plugins %v: %w",
			plugins,
			command.WrapCommandErrorWithEnvironment(out, err, cmd.Environ()),
		)
	}

	log.Debugf(
		"remote-dev-server.sh output: %s",
		diagnosticredact.RecordWithEnvironment(cmd.Environ(), string(out)),
	)
	log.Infof("installed JetBrains plugins: plugins=%v", plugins)

	return nil
}

func (o *GenericJetBrainsServer) getDirectory(baseFolder string) string {
	return path.Join(baseFolder, ".cache", "JetBrains", "RemoteDev", "dist", o.options.ID)
}

func (o *GenericJetBrainsServer) extractArchive(fromPath, toPath string) error {
	//nolint:gosec // path is inside the JetBrains config directory
	file, err := os.Open(fromPath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	return extract.Extract(file, toPath, extract.StripLevels(1))
}

func (o *GenericJetBrainsServer) download(targetFolder string) (string, error) {
	err := os.MkdirAll(targetFolder, 0o750)
	if err != nil {
		return "", err
	}

	downloadURL := o.options.DownloadAmd64
	if runtime.GOARCH == "arm64" {
		downloadURL = o.options.DownloadArm64
	}

	targetPath := path.Join(filepath.ToSlash(targetFolder), o.options.ID+".tar.gz")

	log.Infof("downloading archive: displayName=%s, id=%s", o.options.DisplayName, o.options.ID)
	defer log.Infof(
		"downloaded archive: displayName=%s, id=%s",
		o.options.DisplayName,
		o.options.ID,
	)

	if err := devsyhttp.DownloadToFile(
		context.Background(), downloadURL, targetPath,
		devsyhttp.SkipIfSameSize(),
		devsyhttp.WithProgress(func(r io.Reader, totalSize int64) io.Reader {
			return &ide.ProgressReader{Reader: r, TotalSize: totalSize}
		}),
	); err != nil {
		return "", err
	}

	return targetPath, nil
}
