package rstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	copypkg "github.com/devsy-org/devsy/internal/fscopy"
	devsyhttp "github.com/devsy-org/devsy/internal/http"
	"github.com/devsy-org/devsy/internal/ide"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	BindAddressOption = "BIND_ADDRESS"
)

var Options = ide.Options{
	BindAddressOption: {
		Name:        BindAddressOption,
		Description: "The address to bind the server to locally, e.g. 0.0.0.0:12345",
		Default:     "",
	},
}

const (
	DefaultServerPort = 8787

	downloadFolder = config.ContainerDataDir + "/rstudio-server"
	dataFolder     = "/usr/local/share/devsy/rstudio-server/data"
	// rstudioConfigFolder is where RStudio expects configuration.
	rstudioConfigFolder = "/etc/rstudio"
	preferencesFile     = "rstudio-prefs.json"

	defaultBinaryPathRStudioServer = "/usr/lib/rstudio-server/bin/rstudio-server"
	defaultBinaryPathRServer       = "/usr/lib/rstudio-server/bin/rserver"
)

type preferences struct {
	InitialWorkingDirectory string `json:"initial_working_directory,omitempty"` // RStudio expects snake_case
}

type RStudioServer struct {
	values          map[string]config.OptionValue
	workspaceFolder string
	userName        string
}

func NewRStudioServer(
	workspaceFolder string,
	userName string,
	values map[string]config.OptionValue,
) *RStudioServer {
	return &RStudioServer{
		values:          values,
		workspaceFolder: workspaceFolder,
		userName:        userName,
	}
}

var codenameRegEx = regexp.MustCompile(`\nUBUNTU_CODENAME=(.*)\n`)

func (o *RStudioServer) Install() error {
	debPath := filepath.Join(filepath.ToSlash(downloadFolder), "rstudio-server.deb")
	// R has to be installed
	if !command.ExistsForUser("R", o.userName) {
		return errors.New("the R runtime has to be available in the image to use RStudio")
	}

	// Skip if already installed
	if command.ExistsForUser("rstudio-server", o.userName) {
		log.Debug("RStudio is already installed, skipping installation")
		return nil
	}
	log.Info("Installing RStudio")

	if err := o.installSteps(debPath); err != nil {
		return err
	}
	log.Info("installed RStudio")

	return o.Start()
}

func (o *RStudioServer) Start() error {
	return command.StartBackgroundOnce("rstudio", func() (*exec.Cmd, error) {
		log.Info("Starting RStudio")
		runCommand := "rstudio-server start"
		args := []string{}
		if o.userName != "" {
			args = append(args, "su", o.userName, "-w", "SSH_AUTH_SOCK", "-l", "-c", runCommand)
		} else {
			args = append(args, "sh", "-l", "-c", runCommand)
		}
		cmd := exec.CommandContext(
			context.Background(),
			args[0],
			args[1:]...) // #nosec G204 -- args internally constructed, not user-tainted
		cmd.Dir = o.workspaceFolder
		return cmd, nil
	})
}

func (o *RStudioServer) installSteps(debPath string) error {
	err := ensureGdebi()
	if err != nil {
		return err
	}

	debPath, err = ensureDebAvailable(debPath)
	if err != nil {
		return err
	}

	err = installDeb(debPath)
	if err != nil {
		return err
	}

	err = ensureConfigFolder(o.userName)
	if err != nil {
		return err
	}

	err = setupSingleUserMode(dataFolder, o.userName)
	if err != nil {
		return err
	}

	return setupPreferences(o.workspaceFolder, o.userName)
}

func ensureGdebi() error {
	if !command.Exists("gdebi") {
		log.Info("Installing dependency gdebi-core")
		if err := runInstallerCommand(
			"apt update",
			exec.CommandContext(context.Background(), "apt", "update"),
		); err != nil {
			return err
		}
		return runInstallerCommand(
			"install gdebi core",
			exec.CommandContext(
				context.Background(),
				"apt",
				"-y",
				"install",
				"--no-install-recommends",
				"gdebi-core",
			),
		)
	}

	return nil
}

func getDistroCodename() (string, error) {
	// Base distro needs to be ubuntu
	all, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "", fmt.Errorf("read /etc/os-release: %w", err)
	}
	if !bytes.Contains(all, []byte("ID=ubuntu")) {
		return "", fmt.Errorf(
			"RStudio Server is only supported on ubuntu images, OS information is %s",
			string(all),
		)
	}

	// Find ubuntu release codename
	matches := codenameRegEx.FindStringSubmatch(string(all))
	if len(matches) < 2 {
		return "", fmt.Errorf("unable to find ubuntu release codename")
	}
	ubuntuCodename := strings.Trim(matches[1], `"`)
	log.Debug("Found ubuntu codename", ubuntuCodename)

	return ubuntuCodename, nil
}

func ensureDebAvailable(debPath string) (string, error) {
	if _, err := os.Stat(debPath); !os.IsNotExist(err) {
		return debPath, nil
	}

	log.Info("Rstudio deb not file, downloading")

	codename, err := getDistroCodename()
	if err != nil {
		return "", err
	}

	return downloadRStudioDeb(codename)
}

func downloadRStudioDeb(ubuntuCodename string) (string, error) {
	downloadURL := getDownloadURL(
		"stable",
		ubuntuCodename,
		runtime.GOARCH,
	) // the agent injection already handles the cpu architecture
	log.Infof("Downloading RStudio from %s", downloadURL)

	// Download .deb
	debPath, err := download(downloadFolder, downloadURL)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	log.Info("downloaded RStudio")

	return debPath, nil
}

func getDownloadURL(version, ubuntuCodename, architecture string) string {
	return "https://rstudio.org/download/latest/" + version + "/server/" + ubuntuCodename +
		"/rstudio-server-latest-" + architecture + ".deb"
}

func download(targetFolder, downloadURL string) (string, error) {
	// #nosec G301 -- IDE install dir
	if err := os.MkdirAll(targetFolder, 0o755); err != nil {
		return "", err
	}

	targetPath := filepath.Join(filepath.ToSlash(targetFolder), "rstudio-server.deb")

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

func installDeb(debPath string) error {
	log.Info("Installing deb")

	//nolint:gosec // debPath is the file this process just downloaded into its own install folder
	install := exec.CommandContext(context.Background(), "gdebi", "--non-interactive", debPath)
	if err := runInstallerCommand("install deb", install); err != nil {
		return err
	}

	// The installer unfortunately automatically starts a new rstudio process without reading the configuration.
	// We're stopping that so that our process can take over later on
	if err := runInstallerCommand(
		"stop initial RStudio process",
		exec.CommandContext(context.Background(), defaultBinaryPathRStudioServer, "stop"),
	); err != nil {
		return err
	}

	// The RStudio deb installs into /usr/lib/rstudio-server/bin/rstudio-server by default
	// and symlinks the binaries to /usr/sbin.
	// We need to symlink to /usr/local/bin to ensure remoteUser has access later on
	err := os.Symlink(defaultBinaryPathRStudioServer, "/usr/local/bin/rstudio-server")
	if err != nil {
		return fmt.Errorf("symlink rstudio-server: %w", err)
	}
	err = os.Symlink(defaultBinaryPathRServer, "/usr/local/bin/rserver")
	if err != nil {
		return fmt.Errorf("symlink rserver: %w", err)
	}

	return nil
}

func runInstallerCommand(operation string, cmd *exec.Cmd) error {
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"%s: %w: %s",
			operation,
			err,
			diagnosticredact.EnvironmentRecord(string(out)),
		)
	}
	return nil
}

func ensureConfigFolder(userName string) error {
	err := os.MkdirAll(dataFolder, 0o750)
	if err != nil {
		return err
	}

	err = copypkg.ChownR(dataFolder, userName)
	if err != nil {
		return err
	}

	return nil
}

func setupSingleUserMode(configFolder, userName string) error {
	// Check out https://docs.posit.co/ide/server-pro/rstudio-server-configuration.html for details
	dbConf := fmt.Sprintf(`provider=sqlite
directory=%s`, configFolder)
	dbConfPath := filepath.Join(configFolder, "dbconf.conf")
	//nolint:gosec // the server reads this config after dropping privileges to server-user
	err := os.WriteFile(dbConfPath, []byte(dbConf), 0o644)
	if err != nil {
		return fmt.Errorf("save db conf: %w", err)
	}

	rServerConf := fmt.Sprintf(
		`# https://docs.posit.co/ide/server-pro/access_and_security/server_permissions.html#running-without-permissions
server-user=%s
auth-none=1
auth-minimum-user-id=0

server-data-dir=%s
database-config-file=%s/dbconf.conf
`,
		userName,
		configFolder,
		configFolder,
	)
	serverConfPath := filepath.Join(rstudioConfigFolder, "rserver.conf")
	// The RStudio installer automatically creates an empty file at destConfPath, let's try to remove that first
	_ = os.Remove(serverConfPath)
	//nolint:gosec // the server reads this config after dropping privileges to server-user
	err = os.WriteFile(serverConfPath, []byte(rServerConf), 0o644)
	if err != nil {
		return fmt.Errorf("save rserver conf: %w", err)
	}

	return nil
}

func setupPreferences(workspaceFolder, userName string) error {
	homeDir, err := command.GetHome(userName)
	if err != nil {
		return fmt.Errorf("get home dir")
	}
	prefsDir := filepath.Join(homeDir, ".config", "rstudio")
	err = copypkg.MkdirAllChown(prefsDir, os.ModePerm, userName)
	if err != nil {
		return err
	}

	prefs := preferences{InitialWorkingDirectory: workspaceFolder}
	outPrefs, err := json.Marshal(prefs)
	if err != nil {
		return err
	}

	prefsPath := filepath.Join(prefsDir, preferencesFile)
	err = os.WriteFile(prefsPath, outPrefs, 0o600)
	if err != nil {
		return fmt.Errorf("save preferences: %w", err)
	}
	err = copypkg.Chown(prefsPath, userName)
	if err != nil {
		return err
	}

	return nil
}
