package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	netUrl "net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/devsy-org/api/pkg/auth"
	devsyclientset "github.com/devsy-org/api/pkg/clientset/versioned"
	platformflags "github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/flags/names"
	devsyhttp "github.com/devsy-org/devsy/pkg/http"
	"github.com/devsy-org/devsy/pkg/log"
	devsyopen "github.com/devsy-org/devsy/pkg/open"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/survey"
	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/kubectl/pkg/util/term"
)

const (
	adminValue       = "admin"
	namespaceValue   = "--namespace"
	kubeContextValue = "--kube-context"
)

const (
	DevsyRouterDomainSecret = "loft-router-domain" // #nosec G101
	passwordChangedHint     = "(has been changed)"
	defaultUser             = adminValue

	ingressNginx         = "ingress-nginx"
	helmRepositoryConfig = "--repository-config=''"
	trueString           = "true"
)

var defaultReleaseName = config.PlatformReleaseName

var platformToolCommand = exec.CommandContext

var defaultDeploymentName = "loft" // Need to update helm chart if we change this!

// StartCmd holds the login cmd flags.
type StartCmd struct {
	platformflags.GlobalFlags

	KubeClient       kubernetes.Interface
	RestConfig       *rest.Config
	Context          string
	Values           string
	LocalPort        string
	Version          string
	DockerImage      string
	Namespace        string
	Password         string
	Host             string
	Email            string
	ChartRepo        string
	Product          string
	ChartName        string
	ChartPath        string
	DockerArgs       []string
	Reset            bool
	Insecure         bool
	NoPortForwarding bool
	NoTunnel         bool
	NoLogin          bool
	NoWait           bool
	Upgrade          bool
	ReuseValues      bool
	Docker           bool
}

// NewStartCmd creates a new command.
func NewStartCmd(flags *platformflags.GlobalFlags) *cobra.Command {
	cmd := &StartCmd{
		GlobalFlags: *flags,
		Product:     config.PlatformReleaseName,
		ChartName:   config.PlatformReleaseName,
	}
	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start a Devsy Platform instance",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cmd.registerFlags(startCmd)

	return startCmd
}

// Run runs the command logic.
func (cmd *StartCmd) Run(ctx context.Context) error {
	if cmd.Docker {
		return cmd.startDocker(ctx)
	}

	// only set local port by default in kubernetes installation
	if cmd.LocalPort == "" {
		cmd.LocalPort = "9898"
	}

	if err := cmd.prepare(ctx); err != nil {
		return err
	}

	isInstalled, err := cmd.prepareKubernetes(ctx)
	if err != nil {
		return err
	}

	// Upgrade Devsy if already installed
	if isInstalled {
		return cmd.handleAlreadyExistingInstallation(ctx)
	}

	// Install Devsy
	log.Info("Welcome to Devsy Platform!")
	log.Info("This installer will help you to get started.")

	// make sure we are ready for installing
	if err := cmd.prepareInstall(ctx); err != nil {
		return err
	}

	if err := cmd.upgrade(ctx); err != nil {
		return err
	}

	return cmd.success(ctx)
}

func (cmd *StartCmd) prepareKubernetes(ctx context.Context) (bool, error) {
	// Uninstall already existing instance
	if cmd.Reset {
		err := uninstall(
			ctx,
			cmd.KubeClient,
			cmd.RestConfig,
			uninstallTarget{kubeContext: cmd.Context, namespace: cmd.Namespace},
		)
		if err != nil {
			return false, err
		}
	}

	// Is already installed?
	isInstalled, err := isAlreadyInstalled(ctx, cmd.KubeClient, cmd.Namespace)
	if err != nil {
		return false, err
	}

	// Use default password if none is set
	if cmd.Password == "" {
		defaultPassword, err := getDefaultPassword(ctx, cmd.KubeClient, cmd.Namespace)
		if err != nil {
			return false, err
		}

		cmd.Password = defaultPassword
	}

	return isInstalled, nil
}

func (cmd *StartCmd) appendHostArgs(extraArgs []string) []string {
	if cmd.Host != "" || cmd.NoTunnel {
		extraArgs = append(extraArgs, "--set-string", "env.DISABLE_DEVSY_ROUTER=true")
	}
	if cmd.Host != "" {
		extraArgs = append(
			extraArgs,
			"--set",
			"ingress.enabled=true",
			"--set",
			"ingress.host="+cmd.Host,
		)
		extraArgs = append(extraArgs, "--set", "env.DEVSY_HOST="+cmd.Host)
		extraArgs = append(
			extraArgs,
			"--set",
			"devsyIngress.enabled=true",
			"--set",
			"devsyIngress.host=*."+cmd.Host,
		)
		extraArgs = append(extraArgs, "--set", "env.DEVSY_SUBDOMAIN=*."+cmd.Host)
	}

	return extraArgs
}

func (cmd *StartCmd) buildUpgradeArgs() (extraArgs []string, cleanup func(), err error) {
	cleanup = func() {}
	extraArgs = cmd.appendHostArgs(extraArgs)
	if cmd.Password != "" {
		valuesFile, ferr := writePasswordValuesFile(cmd.Password)
		if ferr != nil {
			return nil, nil, ferr
		}
		cleanup = func() { _ = os.Remove(valuesFile) }
		extraArgs = append(extraArgs, "--values", valuesFile)
	}
	extraArgs = cmd.appendReleaseArgs(extraArgs)

	if cmd.Values != "" {
		absValuesPath, err := filepath.Abs(cmd.Values)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		extraArgs = append(extraArgs, "--values", absValuesPath)
	}

	return extraArgs, cleanup, nil
}

func (cmd *StartCmd) appendReleaseArgs(extraArgs []string) []string {
	if cmd.Version != "" {
		extraArgs = append(extraArgs, "--version", cmd.Version)
	}
	if cmd.Product != "" {
		extraArgs = append(extraArgs, "--set", "product="+cmd.Product)
	}
	if !cmd.Reset && cmd.ReuseValues {
		extraArgs = append(extraArgs, "--reuse-values")
	}
	return extraArgs
}

func writePasswordValuesFile(password string) (string, error) {
	f, err := os.CreateTemp("", config.BinaryName+"-values-*.yaml")
	if err != nil {
		return "", fmt.Errorf("create temp values file: %w", err)
	}
	name := f.Name()
	if _, err := fmt.Fprintf(f, "admin:\n  password: %q\n", password); err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("write temp values file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("close temp values file: %w", err)
	}
	return name, nil
}

func (cmd *StartCmd) retryUpgradeAfterPurge(
	ctx context.Context,
	chartName, chartRepo string,
	extraArgs []string,
) error {
	log.Info("Trying to delete objects blocking current installation")

	manifests, err := getReleaseManifests(
		ctx,
		helmTarget{
			chartName:   chartName,
			chartRepo:   chartRepo,
			kubeContext: cmd.Context,
			namespace:   cmd.Namespace,
		},
		extraArgs,
	)
	if err != nil {
		return err
	}

	cmd.purgeManifests(ctx, manifests)

	// Retry Devsy installation
	err = upgradeRelease(
		ctx,
		helmTarget{
			chartName:   chartName,
			chartRepo:   chartRepo,
			kubeContext: cmd.Context,
			namespace:   cmd.Namespace,
		},
		extraArgs,
	)
	if err != nil {
		return errors.New(
			err.Error() + fmt.Sprintf(
				"\n\nExisting installation failed. Reach out to get help:\n- via Slack: %s (fastest option)\n"+
					"- via Online Chat: %s\n- via Email: %s\n",
				greenBold("https://slack.devsy.sh/"),
				greenBold("https://devsy.sh/"),
				greenBold("dev@devsy.sh"),
			),
		)
	}

	return nil
}

func (cmd *StartCmd) upgrade(ctx context.Context) error {
	extraArgs, cleanup, err := cmd.buildUpgradeArgs()
	if err != nil {
		return err
	}
	defer cleanup()

	chartName := cmd.ChartPath
	chartRepo := ""
	if chartName == "" {
		chartName = cmd.ChartName
		chartRepo = cmd.ChartRepo
	}

	err = upgradeRelease(
		ctx,
		helmTarget{
			chartName:   chartName,
			chartRepo:   chartRepo,
			kubeContext: cmd.Context,
			namespace:   cmd.Namespace,
		},
		extraArgs,
	)
	if err != nil {
		if !cmd.Reset {
			return errors.New(
				err.Error() + fmt.Sprintf(
					"\n\nIf want to purge and reinstall Devsy Platform, run: %s\n",
					greenBold("devsy platform start --reset"),
				),
			)
		}

		// Try to purge Devsy and retry install
		return cmd.retryUpgradeAfterPurge(ctx, chartName, chartRepo, extraArgs)
	}

	return nil
}

func (cmd *StartCmd) purgeManifests(ctx context.Context, manifests string) {
	kubectlDelete := exec.CommandContext(ctx, // #nosec G204 -- args are internally constructed
		"kubectl", "delete", "-f", "-",
		"--context", cmd.Context,
		namespaceValue, cmd.Namespace,
		"--ignore-not-found=true",
		"--grace-period=0", "--force",
	)
	kubectlDelete.Stdin = strings.NewReader(manifests)
	kubectlDelete.Stdout = os.Stdout
	kubectlDelete.Stderr = os.Stderr
	_ = kubectlDelete.Run()
}

func (cmd *StartCmd) success(ctx context.Context) error {
	if cmd.NoWait {
		return nil
	}

	// wait until deployment is ready
	devsyPod, err := cmd.waitForDeployment(ctx)
	if err != nil {
		return err
	}

	// check if installed locally
	if isInstalledLocally(ctx, cmd.KubeClient, cmd.Namespace) {
		return cmd.successLocalOrRouter(ctx, devsyPod)
	}

	// get login link
	log.Info("Checking Devsy status")
	host, err := getIngressHost(ctx, cmd.KubeClient, cmd.Namespace)
	if err != nil {
		return err
	}

	usePortForward, err := cmd.confirmPortForwardIfUnreachable(ctx, host)
	if err != nil {
		return err
	}
	if usePortForward {
		return cmd.successLocal()
	}

	return cmd.successRemote(ctx, host)
}

func (cmd *StartCmd) successLocalOrRouter(ctx context.Context, devsyPod *corev1.Pod) error {
	// check if devsy domain secret is there
	if !cmd.NoTunnel {
		devsyRouterDomain, err := cmd.pingDevsyRouter(ctx, devsyPod)
		if err != nil {
			log.Errorf("Error retrieving devsy router domain: %v", err)
			log.Info("Fallback to use port-forwarding")
		} else if devsyRouterDomain != "" {
			return cmd.successDevsyRouter(devsyRouterDomain)
		}
	}

	return cmd.successLocal()
}

func (cmd *StartCmd) confirmPortForwardIfUnreachable(
	ctx context.Context,
	host string,
) (bool, error) {
	reachable, err := isHostReachable(ctx, host)
	if reachable && err == nil {
		return false, nil
	}

	const (
		YesOption = "Yes"
		NoOption  = "No, re-run the DNS check"
	)

	answer, err := log.QuestionDefault(&survey.QuestionOptions{
		Question:     "Unable to reach Devsy at https://" + host + ". Do you want to start port-forwarding instead?",
		DefaultValue: YesOption,
		Options: []string{
			YesOption,
			NoOption,
		},
	})
	if err != nil {
		return false, err
	}

	return answer == YesOption, nil
}

func (cmd *StartCmd) successRemote(ctx context.Context, host string) error {
	ready, err := isHostReachable(ctx, host)
	if err != nil {
		return err
	} else if ready {
		cmd.printRemoteSuccessMessage(host)
		return nil
	}

	printDNSConfigurationRequired(host)

	if err := waitForHostReachable(ctx, host); err != nil {
		return err
	}

	log.Info("Devsy Platform is reachable at https://" + host)

	cmd.printRemoteSuccessMessage(host)
	return nil
}

func (cmd *StartCmd) printRemoteSuccessMessage(host string) {
	url := "https://" + host

	password := cmd.Password
	if password == "" {
		password = passwordChangedHint
	}

	fmt.Fprintf(os.Stderr, `

##########################   LOGIN   ############################

Username: `+greenBold(adminValue)+`
Password: `+greenBold(password)+`  # Change via UI or via: `+greenBold("devsy platform user reset-password")+`

Login via UI:  %s
Login via CLI: %s

!!! You must accept the untrusted certificate in your browser !!!

Follow this guide to add a valid certificate: %s

#################################################################

Devsy Platform was successfully installed and can now be reached at: %s

Thanks for using Devsy Platform!
`,
		greenBold(url),
		greenBold("devsy platform login "+url),
		"https://devsy.sh/docs/administration/ssl",
		url)
}

func printDNSConfigurationRequired(host string) {
	fmt.Fprint(os.Stderr, `

###################################     DNS CONFIGURATION REQUIRED     ##################################

Create a DNS A-record for `+host+` with the EXTERNAL-IP of your nginx-ingress controller.
To find this EXTERNAL-IP, run the following command and look at the output:

> kubectl get services -n ingress-nginx
                                                     |---------------|
NAME                       TYPE           CLUSTER-IP | EXTERNAL-IP   |  PORT(S)                      AGE
ingress-nginx-controller   LoadBalancer   10.0.0.244 | XX.XXX.XXX.XX |  80:30984/TCP,443:31758/TCP   19m
                                                     |^^^^^^^^^^^^^^^|

EXTERNAL-IP may be 'pending' for a while until your cloud provider has created a new load balancer.

#########################################################################################################

The command will wait until Devsy Platform is reachable under the host.

`)

	log.Info(
		"Waiting for you to configure DNS, so Devsy Platform can be reached on https://" + host,
	)
}

func waitForHostReachable(ctx context.Context, host string) error {
	return wait.PollUntilContextTimeout(
		ctx,
		5*time.Second,
		platform.Timeout(),
		true,
		func(ctx context.Context) (done bool, err error) {
			return isHostReachable(ctx, host)
		},
	)
}

func (cmd *StartCmd) successLocal() error {
	url := "https://localhost:" + cmd.LocalPort

	if !cmd.NoLogin {
		err := cmd.login(url)
		if err != nil {
			return err
		}
	}

	password := cmd.Password
	if password == "" {
		password = passwordChangedHint
	}

	fmt.Fprintf(os.Stderr, `

##########################   LOGIN   ############################

Username: `+greenBold(adminValue)+`
Password: `+greenBold(password)+`  # Change via UI or via: `+greenBold("devsy platform user reset-password")+`

Login via UI:  %s
Login via CLI: %s

!!! You must accept the untrusted certificate in your browser !!!

#################################################################

Devsy Platform was successfully installed.

Thanks for using Devsy Platform!
`, greenBold(url), greenBold("devsy platform login"+" --insecure "+url))
	blockChan := make(chan bool)
	<-blockChan
	return nil
}

func (cmd *StartCmd) prepareInstall(ctx context.Context) error {
	// delete admin user & secret
	return uninstall(
		ctx,
		cmd.KubeClient,
		cmd.RestConfig,
		uninstallTarget{kubeContext: cmd.Context, namespace: cmd.Namespace},
	)
}

func (cmd *StartCmd) prepare(ctx context.Context) error {
	loader, err := client.NewClientFromPath(cmd.Config)
	if err != nil {
		return err
	}

	kubeClientConfig, err := cmd.resolveKubeConfig(loader)
	if err != nil {
		return err
	}

	if err := checkCLITools(ctx, cmd.Context); err != nil {
		return err
	}

	cmd.RestConfig, err = kubeClientConfig.ClientConfig()
	if err != nil {
		return fmt.Errorf(
			"there is an error loading your current kube config (%w), make sure you have access "+
				"to a kubernetes cluster and the command `kubectl get namespaces` is working",
			err,
		)
	}
	cmd.KubeClient, err = kubernetes.NewForConfig(cmd.RestConfig)
	if err != nil {
		return fmt.Errorf(
			"there is an error loading your current kube config (%w), make sure you have access "+
				"to a kubernetes cluster and the command `kubectl get namespaces` is working",
			err,
		)
	}

	// Check if cluster has RBAC correctly configured
	_, err = cmd.KubeClient.RbacV1().
		ClusterRoles().
		Get(ctx, "cluster-admin", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf(
			"error retrieving cluster role 'cluster-admin': %w. Make sure RBAC is correctly configured in your cluster",
			err,
		)
	}

	return nil
}

func (cmd *StartCmd) resolveKubeConfig(
	loader client.Client,
) (clientcmd.ClientConfig, error) {
	cfg := loader.Config()

	kubeClientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)

	kubeConfig, err := kubeClientConfig.RawConfig()
	if err != nil {
		return nil, fmt.Errorf(
			"there is an error loading your current kube config (%w), make sure you have access "+
				"to a kubernetes cluster and the command `kubectl get namespaces` is working",
			err,
		)
	}

	contextToLoad := kubeConfig.CurrentContext
	if cmd.Context != "" {
		contextToLoad = cmd.Context
	} else if cfg.LastInstallContext != "" && cfg.LastInstallContext != contextToLoad {
		contextToLoad, err = log.QuestionDefault(&survey.QuestionOptions{
			Question: "Seems like you try to use 'devsy platform start' with a different kubernetes context than before. " +
				"Choose which kubernetes context you want to use",
			DefaultValue: contextToLoad,
			Options:      []string{contextToLoad, cfg.LastInstallContext},
		})
		if err != nil {
			return nil, err
		}
	}
	cmd.Context = contextToLoad

	cfg.LastInstallContext = contextToLoad
	_ = loader.Save()

	return clientcmd.NewNonInteractiveClientConfig(
		kubeConfig,
		contextToLoad,
		&clientcmd.ConfigOverrides{},
		clientcmd.NewDefaultClientConfigLoadingRules(),
	), nil
}

func checkCLITools(ctx context.Context, kubeContext string) error {
	_, err := exec.LookPath("helm")
	if err != nil {
		return fmt.Errorf(
			"seems like helm is not installed. Helm is required for the installation of devsy. " +
				"Visit https://helm.sh/docs/intro/install/ for install instructions",
		)
	}

	output, err := platformToolCommand(ctx, "helm", "version").CombinedOutput()
	if err != nil {
		detail := diagnosticredact.EnvironmentRecord(string(output))
		return fmt.Errorf("seems like there are issues with your helm client: \n\n%s", detail)
	}

	_, err = exec.LookPath("kubectl")
	if err != nil {
		return fmt.Errorf(
			"seems like kubectl is not installed. Kubectl is required for the installation of devsy. " +
				"Visit https://kubernetes.io/docs/tasks/tools/install-kubectl/ for install instructions",
		)
	}

	kubectlCmd := platformToolCommand(
		ctx,
		"kubectl",
		"version",
		"--context",
		kubeContext,
	) // #nosec G204
	output, err = kubectlCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"seems like kubectl cannot connect to your Kubernetes cluster: \n\n%s",
			diagnosticredact.EnvironmentRecord(string(output)),
		)
	}

	return nil
}

func (cmd *StartCmd) handleAlreadyExistingInstallation(ctx context.Context) error {
	enableIngress := false

	// Only ask if ingress should be enabled if --upgrade flag is not provided
	if !cmd.Upgrade && term.IsTerminal(os.Stdin) {
		var err error
		enableIngress, err = cmd.promptEnableIngress(ctx)
		if err != nil {
			return err
		}
	}

	// Only upgrade if --upgrade flag is present or user decided to enable ingress
	if cmd.Upgrade || enableIngress {
		err := cmd.upgrade(ctx)
		if err != nil {
			return err
		}
	}

	return cmd.success(ctx)
}

func (cmd *StartCmd) promptEnableIngress(ctx context.Context) (bool, error) {
	log.Info("Existing instance found.")

	// Check if Devsy is installed in a local cluster
	isLocal := isInstalledLocally(ctx, cmd.KubeClient, cmd.Namespace)

	// Skip question if --host flag is provided
	enableIngress := cmd.Host != ""
	if !enableIngress {
		return false, nil
	}

	if isLocal {
		confirmedLocal, err := cmd.confirmLocalCluster()
		if err != nil {
			return false, err
		}

		isLocal = confirmedLocal
	}

	if isLocal {
		anyway, err := cmd.confirmIngressOnLocal()
		if err != nil {
			return false, err
		}

		enableIngress = anyway
	}

	if !enableIngress {
		return false, nil
	}

	if err := cmd.ensureHostAndIngress(ctx); err != nil {
		return false, err
	}

	return true, nil
}

func (cmd *StartCmd) confirmLocalCluster() (bool, error) {
	// Confirm with user if this is a local cluster
	const (
		YesOption = "Yes"
		NoOption  = "No, my cluster is running not locally (GKE, EKS, Bare Metal, etc.)"
	)

	answer, err := log.QuestionDefault(&survey.QuestionOptions{
		Question:     "Seems like your cluster is running locally (docker desktop, minikube, kind etc.). Is that correct?",
		DefaultValue: YesOption,
		Options: []string{
			YesOption,
			NoOption,
		},
	})
	if err != nil {
		return false, err
	}

	return answer == YesOption, nil
}

func (cmd *StartCmd) confirmIngressOnLocal() (bool, error) {
	// Confirm with user if ingress should be installed in local cluster
	var (
		YesOption = "Yes, enable the ingress anyway"
		NoOption  = "No"
	)

	answer, err := log.QuestionDefault(&survey.QuestionOptions{
		Question: "Enabling ingress is usually only useful for remote clusters. " +
			"Do you still want to deploy the ingress to your local cluster?",
		DefaultValue: NoOption,
		Options: []string{
			NoOption,
			YesOption,
		},
	})
	if err != nil {
		return false, err
	}

	return answer == YesOption, nil
}

func (cmd *StartCmd) ensureHostAndIngress(ctx context.Context) error {
	// Ask for hostname if --host flag is not provided
	if cmd.Host == "" {
		host, err := enterHostNameQuestion()
		if err != nil {
			return err
		}

		cmd.Host = host
	} else {
		log.Info("Will enable an ingress with hostname: " + cmd.Host)
	}

	if term.IsTerminal(os.Stdin) {
		err := ensureIngressController(ctx, cmd.KubeClient, cmd.Context)
		if err != nil {
			return fmt.Errorf("install ingress controller: %w", err)
		}
	}

	return nil
}

func (cmd *StartCmd) waitForDeployment(ctx context.Context) (*corev1.Pod, error) {
	// wait for devsy pod to start
	log.Info("waiting for Devsy Platform pod to be running")
	devsyPod, err := platform.WaitForPodReady(ctx, cmd.KubeClient, cmd.Namespace)
	log.Infof("release Pod started")
	if err != nil {
		return nil, err
	}

	// ensure user admin secret is there
	isNewPassword, err := ensureAdminPassword(
		ctx,
		cmd.KubeClient,
		cmd.RestConfig,
		cmd.Password,
	)
	if err != nil {
		return nil, err
	}

	// If password is different than expected
	if isNewPassword {
		cmd.Password = ""
	}

	return devsyPod, nil
}

func (cmd *StartCmd) pingDevsyRouter(ctx context.Context, devsyPod *corev1.Pod) (string, error) {
	devsyRouterSecret, err := cmd.KubeClient.CoreV1().
		Secrets(devsyPod.Namespace).
		Get(ctx, DevsyRouterDomainSecret, metav1.GetOptions{})
	if err != nil {
		if kerrors.IsNotFound(err) {
			return "", nil
		}

		return "", fmt.Errorf("find devsy router domain secret: %w", err)
	} else if devsyRouterSecret.Data == nil || len(devsyRouterSecret.Data["domain"]) == 0 {
		return "", nil
	}

	// get the domain from secret
	devsyRouterDomain := string(devsyRouterSecret.Data["domain"])

	// Readiness probe only: no credentials are sent, so an untrusted
	// certificate (fresh ingress, self-signed) must not read as "unreachable".
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: devsyhttp.TLSConfig(true),
		},
	}
	defer httpClient.CloseIdleConnections()
	log.Infof("Waiting until Devsy Platform is reachable at https://%s", devsyRouterDomain)
	err = wait.PollUntilContextTimeout(
		ctx,
		time.Second*3,
		time.Minute*5,
		true,
		func(ctx context.Context) (bool, error) {
			req, err := http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				"https://"+devsyRouterDomain+"/version",
				nil,
			)
			if err != nil {
				return false, nil
			}

			resp, err := httpClient.Do(req)
			if err != nil {
				return false, nil
			}
			defer func() { _ = resp.Body.Close() }()

			return resp.StatusCode == http.StatusOK, nil
		},
	)
	if err != nil {
		return "", err
	}

	return devsyRouterDomain, nil
}

func (cmd *StartCmd) successDevsyRouter(url string) error {
	if !cmd.NoLogin {
		err := cmd.login(url)
		if err != nil {
			return err
		}
	}

	url = "https://" + url

	password := cmd.Password
	if password == "" {
		password = passwordChangedHint
	}

	fmt.Fprintf(os.Stderr, `

##########################   LOGIN   ############################

Username: `+greenBold(adminValue)+`
Password: `+greenBold(password)+`  # Change via UI or via: `+greenBold("devsy platform user reset-password")+`

Login via UI:  %s
Login via CLI: %s

#################################################################

Devsy Platform was successfully installed and can now be reached at: %s

Thanks for using Devsy Platform!
`,
		greenBold(url),
		greenBold("devsy platform login"+" "+url),
		url,
	)
	return nil
}

func (cmd *StartCmd) login(url string) error {
	if !strings.HasPrefix(url, "https://") {
		url = "https://" + url
	}

	// check if we are already logged in
	if cmd.isLoggedIn(url) {
		// still open the UI
		err := devsyopen.Run(url)
		if err != nil {
			return fmt.Errorf("couldn't open the login page in a browser: %w", err)
		}

		return nil
	}

	// log into the CLI
	err := cmd.loginViaCLI(url)
	if err != nil {
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			log.Warnf(
				"Skipping automatic login, the certificate of %s is not trusted: %v. "+
					"Re-run with --%s or set %s=true to accept a self-signed certificate",
				url, err, names.Insecure, config.EnvInsecureTLS,
			)
			return nil
		}
		return err
	}

	// log into the UI
	err = cmd.loginUI(url)
	if err != nil {
		return err
	}

	return nil
}

func (cmd *StartCmd) loginViaCLI(url string) error {
	loginPath := "%s/auth/password/login"

	loginRequest := auth.PasswordLoginRequest{
		Username: defaultUser,
		Password: cmd.Password,
	}
	loginRequestBytes, err := json.Marshal(loginRequest) //nolint:gosec // login request body
	if err != nil {
		return err
	}
	loginRequestBuf := bytes.NewBuffer(loginRequestBytes)
	tr := &http.Transport{TLSClientConfig: devsyhttp.TLSConfig(cmd.insecureTLS())}
	defer tr.CloseIdleConnections()
	httpClient := &http.Client{Transport: tr}

	resp, err := httpClient.Post(fmt.Sprintf(loginPath, url), "application/json", loginRequestBuf)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	accessKey := &auth.AccessKey{}
	err = json.Unmarshal(body, accessKey)
	if err != nil {
		return err
	}

	// log into devsy
	loader, err := client.NewClientFromPath(cmd.Config)
	if err != nil {
		return err
	}

	url = strings.TrimSuffix(url, "/")
	err = loader.LoginWithAccessKey(url, accessKey.AccessKey, cmd.insecureTLS(), false)
	if err != nil {
		return err
	}

	log.Infof("logged in via CLI: url=%s", url)

	return nil
}

// insecureTLS reports whether the user opted in to skipping certificate
// verification for the platform endpoint, via --insecure or DEVSY_INSECURE_TLS.
func (cmd *StartCmd) insecureTLS() bool {
	return cmd.Insecure || devsyhttp.InsecureTLSEnabled()
}

func (cmd *StartCmd) loginUI(url string) error {
	queryString := fmt.Sprintf(
		"username=%s&password=%s",
		defaultUser,
		netUrl.QueryEscape(cmd.Password),
	)
	loginURL := fmt.Sprintf("%s/login#%s", url, queryString)

	err := devsyopen.Run(loginURL)
	if err != nil {
		return fmt.Errorf("couldn't open the login page in a browser: %w", err)
	}

	log.Infof("If the browser does not open automatically, navigate to %s", loginURL)

	return nil
}

func (cmd *StartCmd) isLoggedIn(url string) bool {
	url = strings.TrimPrefix(url, "https://")

	c, err := client.NewClientFromPath(cmd.Config)
	return err == nil &&
		strings.TrimPrefix(
			strings.TrimSuffix(c.Config().Host, "/"),
			"https://",
		) == strings.TrimSuffix(
			url,
			"/",
		)
}

func isAlreadyInstalled(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	namespace string,
) (bool, error) {
	_, err := kubeClient.AppsV1().
		Deployments(namespace).
		Get(ctx, defaultDeploymentName, metav1.GetOptions{})
	if err != nil {
		if kerrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("error accessing kubernetes cluster: %w", err)
	}

	return true, nil
}

func getDefaultPassword(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	namespace string,
) (string, error) {
	devsyNamespace, err := kubeClient.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		if kerrors.IsNotFound(err) {
			devsyNamespace, err := kubeClient.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
				Name: namespace,
			}, metav1.CreateOptions{})
			if err != nil {
				return "", err
			}

			return string(devsyNamespace.UID), nil
		}

		return "", err
	}

	return string(devsyNamespace.UID), nil
}

func isInstalledLocally(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	namespace string,
) bool {
	_, err := kubeClient.NetworkingV1().
		Ingresses(namespace).
		Get(ctx, "loft-ingress", metav1.GetOptions{})
	if err != nil && !kerrors.IsNotFound(err) {
		_, err = kubeClient.NetworkingV1beta1().
			Ingresses(namespace).
			Get(ctx, "loft-ingress", metav1.GetOptions{})
		return kerrors.IsNotFound(err)
	}

	return kerrors.IsNotFound(err)
}

func enterHostNameQuestion() (string, error) {
	return log.QuestionDefault(&survey.QuestionOptions{
		Question: fmt.Sprintf(
			"Enter a hostname for your %s instance (e.g. loft.my-domain.tld): \n ",
			config.ProductNamePlatform,
		),
		ValidationFunc: func(answer string) error {
			u, err := netUrl.Parse("https://" + answer)
			if err != nil || u.Path != "" || u.Port() != "" || len(strings.Split(answer, ".")) < 2 {
				return fmt.Errorf(
					"enter a valid hostname without protocol (https://), without path and without port, " +
						"e.g. loft.my-domain.tld",
				)
			}
			return nil
		},
	})
}

func ensureIngressController(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	kubeContext string,
) error {
	// first create an ingress controller
	const (
		YesOption = "Yes"
		NoOption  = "No, I already have an ingress controller installed."
	)

	answer, err := log.QuestionDefault(&survey.QuestionOptions{
		Question:     "Ingress controller required. Should the nginx-ingress controller be installed?",
		DefaultValue: YesOption,
		Options: []string{
			YesOption,
			NoOption,
		},
	})
	if err != nil {
		return err
	}

	if answer == YesOption {
		return installNginxIngress(ctx, kubeClient, kubeContext)
	}

	return nil
}

func installNginxIngress(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	kubeContext string,
) error {
	args := []string{
		"install",
		ingressNginx,
		ingressNginx,
		helmRepositoryConfig,
		"--repo",
		"https://kubernetes.github.io/ingress-nginx",
		kubeContextValue,
		kubeContext,
		namespaceValue,
		ingressNginx,
		"--create-namespace",
		"--set-string",
		"controller.config.hsts=false",
		"--wait",
	}
	fmt.Fprint(os.Stderr, "\n")
	log.Infof("Executing command: helm %s\n", strings.Join(args, " "))
	log.Info("Waiting for ingress controller deployment, this can take several minutes")
	helmCmd := platformToolCommand(
		ctx,
		"helm",
		args...) // #nosec G204 -- helm args are constructed internally
	output, err := helmCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"error during helm command: %s (%w)",
			diagnosticredact.EnvironmentRecord(string(output)),
			err,
		)
	}

	list, err := kubeClient.CoreV1().Secrets(ingressNginx).List(ctx, metav1.ListOptions{
		LabelSelector: "name=ingress-nginx,owner=helm,status=deployed",
	})
	if err != nil {
		return err
	}

	if len(list.Items) == 1 {
		if err := labelIngressSecret(ctx, kubeClient, list.Items[0]); err != nil {
			return err
		}
	}

	log.Info("installed ingress-nginx to your kubernetes cluster!")

	return nil
}

func labelIngressSecret(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	secret corev1.Secret,
) error {
	originalSecret := secret.DeepCopy()
	secret.Labels["devsy.sh/app"] = trueString
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}

	secret.Annotations["devsy.sh/url"] = "https://kubernetes.github.io/ingress-nginx"
	originalJSON, err := json.Marshal(originalSecret)
	if err != nil {
		return err
	}
	modifiedJSON, err := json.Marshal(secret)
	if err != nil {
		return err
	}
	data, err := jsonpatch.CreateMergePatch(originalJSON, modifiedJSON)
	if err != nil {
		return err
	}
	_, err = kubeClient.CoreV1().
		Secrets(secret.Namespace).
		Patch(ctx, secret.Name, types.MergePatchType, data, metav1.PatchOptions{})
	if err != nil {
		return err
	}

	return nil
}

func ensureAdminPassword(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	restConfig *rest.Config,
	password string,
) (bool, error) {
	devsyClient, err := devsyclientset.NewForConfig(restConfig)
	if err != nil {
		return false, err
	}

	admin, err := devsyClient.StorageV1().Users().Get(ctx, adminValue, metav1.GetOptions{})
	switch {
	case err != nil && !kerrors.IsNotFound(err):
		return false, err
	case admin == nil:
		admin, err = devsyClient.StorageV1().Users().Create(ctx, &storagev1.User{
			Name: adminValue,
			Spec: storagev1.UserSpec{
				Username: adminValue,
				Email:    "test@domain.tld",
				Subject:  adminValue,
				Groups:   []string{"system:masters"},
				PasswordRef: &storagev1.SecretRef{
					SecretName:      "loft-user-secret-admin",
					SecretNamespace: "loft",
					Key:             "password",
				},
			},
		}, metav1.CreateOptions{})
		if err != nil {
			return false, err
		}
	case passwordRefIncomplete(admin.Spec.PasswordRef):
		return false, nil
	}

	return ensureAdminPasswordSecret(ctx, kubeClient, admin.Spec.PasswordRef, password)
}

func passwordRefIncomplete(ref *storagev1.SecretRef) bool {
	return ref == nil || ref.SecretName == "" || ref.SecretNamespace == ""
}

func ensureAdminPasswordSecret(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	ref *storagev1.SecretRef,
	password string,
) (bool, error) {
	key := ref.Key
	if key == "" {
		key = "password"
	}

	passwordHash := fmt.Sprintf("%x", sha256.Sum256([]byte(password)))

	secret, err := kubeClient.CoreV1().
		Secrets(ref.SecretNamespace).
		Get(ctx, ref.SecretName, metav1.GetOptions{})
	if err != nil && !kerrors.IsNotFound(err) {
		return false, err
	} else if err == nil {
		existingPasswordHash, keyExists := secret.Data[key]
		if keyExists {
			return (string(existingPasswordHash) != passwordHash), nil
		}

		secret.Data[key] = []byte(passwordHash)
		_, err = kubeClient.CoreV1().
			Secrets(secret.Namespace).
			Update(ctx, secret, metav1.UpdateOptions{})
		if err != nil {
			return false, fmt.Errorf("update admin password secret: %w", err)
		}
		return false, nil
	}

	// recreate the password secret if missing, e.g. after the loft namespace was deleted without the admin user
	secret = &corev1.Secret{
		Name:      ref.SecretName,
		Namespace: ref.SecretNamespace,
		Data: map[string][]byte{
			key: []byte(passwordHash),
		},
	}
	_, err = kubeClient.CoreV1().
		Secrets(secret.Namespace).
		Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("create admin password secret: %w", err)
	}

	log.Info("recreated admin password secret")
	return false, nil
}

func getIngressHost(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	namespace string,
) (string, error) {
	ingress, err := kubeClient.NetworkingV1().
		Ingresses(namespace).
		Get(ctx, "loft-ingress", metav1.GetOptions{})
	if err != nil {
		ingress, err := kubeClient.NetworkingV1beta1().
			Ingresses(namespace).
			Get(ctx, "loft-ingress", metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		// find host
		for _, rule := range ingress.Spec.Rules {
			return rule.Host, nil
		}
	} else {
		// find host
		for _, rule := range ingress.Spec.Rules {
			return rule.Host, nil
		}
	}

	return "", fmt.Errorf(
		"couldn't find any host in loft ingress '%s/loft-ingress', "+
			"make sure you have not changed any deployed resources",
		namespace,
	)
}

type version struct {
	Version string `json:"version"`
}

func isHostReachable(ctx context.Context, host string) (bool, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	// we disable http2 as Kubernetes has problems with this
	transport.ForceAttemptHTTP2 = false
	// Readiness probe only: no credentials are sent, see pingDevsyRouter.
	transport.TLSClientConfig = devsyhttp.TLSConfig(true)
	// wait until devsy is reachable at the given url
	client := &http.Client{Transport: transport}
	url := "https://" + host + "/version"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, fmt.Errorf("error creating request with context: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			return false, nil
		}

		v := &version{}
		err = json.Unmarshal(out, v)
		if err != nil {
			return false, fmt.Errorf(
				"error decoding response from %s: %w. Try running '%s --reset'",
				url,
				err,
				"devsy platform start",
			)
		} else if v.Version == "" {
			return false, fmt.Errorf(
				"unexpected response from %s: %s. Try running '%s --reset'",
				url,
				string(out),
				"devsy platform start",
			)
		}

		return true, nil
	}

	return false, nil
}

// helmTarget names the chart and the cluster a helm call acts on.
type helmTarget struct {
	chartName   string
	chartRepo   string
	kubeContext string
	namespace   string
}

func helmArgs(args []string, target helmTarget, extraArgs []string) []string {
	args = append(
		args,
		helmRepositoryConfig,
		kubeContextValue,
		target.kubeContext,
		namespaceValue,
		target.namespace,
	)
	if target.chartRepo != "" {
		args = append(args, "--repo", target.chartRepo)
	}
	return append(args, extraArgs...)
}

func setHelmWorkdir(cmd *exec.Cmd, target helmTarget) error {
	if target.chartRepo == "" {
		return nil
	}
	workdir, err := getHelmWorkdir(target.chartName)
	if err != nil {
		return err
	}
	cmd.Dir = workdir
	return nil
}

func upgradeRelease(
	ctx context.Context,
	target helmTarget,
	extraArgs []string,
) error {
	// now we install devsy
	args := make([]string, 0, 12+len(extraArgs))
	args = append(args,
		"upgrade",
		defaultReleaseName,
		target.chartName,
		"--install",
		"--create-namespace",
	)
	args = helmArgs(args, target, extraArgs)

	fmt.Fprint(os.Stderr, "\n")
	log.Infof("Executing command: helm %s\n", strings.Join(args, " "))
	log.Info("Waiting for helm command, this can take up to several minutes")
	helmCmd := platformToolCommand(
		ctx,
		"helm",
		args...) // #nosec G204 -- helm args are constructed internally
	if err := setHelmWorkdir(helmCmd, target); err != nil {
		return err
	}
	output, err := helmCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"error during helm command: %s (%w)",
			diagnosticredact.EnvironmentRecord(string(output)),
			err,
		)
	}

	log.Infof("Devsy Platform has been deployed to your cluster!")
	return nil
}

func getReleaseManifests(
	ctx context.Context,
	target helmTarget,
	extraArgs []string,
) (string, error) {
	args := make([]string, 0, 10+len(extraArgs))
	args = append(args,
		"template",
		defaultReleaseName,
		target.chartName,
	)
	args = helmArgs(args, target, extraArgs)

	helmCmd := platformToolCommand(
		ctx,
		"helm",
		args...) // #nosec G204 -- helm args are constructed internally
	if err := setHelmWorkdir(helmCmd, target); err != nil {
		return "", err
	}
	output, err := helmCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf(
			"error during helm command: %s (%w)",
			diagnosticredact.EnvironmentRecord(string(output)),
			err,
		)
	}
	return string(output), nil
}

func getHelmWorkdir(chartName string) (string, error) {
	// If chartName folder exists, check temp dir next
	if _, err := os.Stat(chartName); err == nil {
		tempDir := os.TempDir()

		// If tempDir/chartName folder exists, create temp folder
		if _, err := os.Stat(path.Join(tempDir, chartName)); err == nil {
			tempDir, err = os.MkdirTemp(tempDir, chartName)
			if err != nil {
				return "", errors.New(
					"problematic directory `" + chartName + "` found: execute command in a different folder",
				)
			}
		}

		// Use tempDir
		return tempDir, nil
	}

	// Use current workdir
	return "", nil
}

// greenBold wraps s in ANSI escape codes for green bold text.
func greenBold(s string) string {
	return "\033[32;1m" + s + "\033[0m"
}
