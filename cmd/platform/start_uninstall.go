package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	devsyclientset "github.com/devsy-org/api/pkg/clientset/versioned"
	storageclientv1 "github.com/devsy-org/api/pkg/clientset/versioned/typed/storage/v1"
	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset"
)

// uninstallTarget identifies the kube context and namespace Devsy Platform is installed in.
type uninstallTarget struct {
	kubeContext string
	namespace   string
}

// Helm flags used when uninstalling Devsy Platform.
const (
	helmKubeContextFlag = "--kube-context"
	helmNamespaceFlag   = "--namespace"
)

func uninstall(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	restConfig *rest.Config,
	target uninstallTarget,
) error {
	if err := runHelmUninstall(ctx, kubeClient, target.kubeContext, target.namespace); err != nil {
		return err
	}

	if err := cleanupPlatformResources(ctx, kubeClient, restConfig, target.namespace); err != nil {
		return err
	}

	fmt.Fprint(os.Stderr, "\n")
	log.Info("uninstalled Devsy Platform")
	fmt.Fprint(os.Stderr, "\n")

	return nil
}

func runHelmUninstall(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	kubeContext, namespace string,
) error {
	releaseName, err := resolveReleaseName(ctx, kubeClient, namespace)
	if err != nil {
		return err
	}

	args := []string{
		"uninstall",
		releaseName,
		helmKubeContextFlag,
		kubeContext,
		helmNamespaceFlag,
		namespace,
	}
	log.Infof("Executing command: helm %s", strings.Join(args, " "))
	helmCmd := exec.CommandContext(ctx, "helm", args...) // #nosec G204 -- internally constructed
	runHelmUninstallCommand(helmCmd)
	return nil
}

func runHelmUninstallCommand(cmd *exec.Cmd) {
	output, err := cmd.CombinedOutput()
	if err != nil {
		log.Errorf("error during helm command: %s (%v)",
			diagnosticredact.RecordWithEnvironment(cmd.Environ(), string(output)), err)
	}
}

func cleanupPlatformResources(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	restConfig *rest.Config,
	namespace string,
) error {
	apiRegistrationClient, err := clientset.NewForConfig(restConfig)
	if err != nil {
		return err
	}

	err = deleteIgnoreNotFound(func() error {
		return apiRegistrationClient.ApiregistrationV1().
			APIServices().
			Delete(ctx, "v1.management.devsy.sh", metav1.DeleteOptions{})
	})
	if err != nil {
		return err
	}

	if err := deleteUser(ctx, restConfig, "admin"); err != nil {
		return err
	}

	return deleteRemainingAgentResources(ctx, kubeClient, apiRegistrationClient, namespace)
}

func deleteRemainingAgentResources(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	apiRegistrationClient *clientset.Clientset,
	namespace string,
) error {
	return deleteIgnoreNotFound(
		func() error {
			return kubeClient.CoreV1().
				Secrets(namespace).
				Delete(ctx, "loft-user-secret-admin", metav1.DeleteOptions{})
		},
		func() error {
			return kubeClient.CoreV1().
				Secrets(namespace).
				Delete(ctx, DevsyRouterDomainSecret, metav1.DeleteOptions{})
		},
		func() error {
			return kubeClient.AdmissionregistrationV1().
				ValidatingWebhookConfigurations().
				Delete(ctx, "loft-agent", metav1.DeleteOptions{})
		},
		func() error {
			return apiRegistrationClient.ApiregistrationV1().
				APIServices().
				Delete(ctx, "v1alpha1.tenancy.kiosk.sh", metav1.DeleteOptions{})
		},
		func() error {
			return apiRegistrationClient.ApiregistrationV1().
				APIServices().
				Delete(ctx, "v1.cluster.devsy.sh", metav1.DeleteOptions{})
		},
		func() error {
			return kubeClient.CoreV1().
				ConfigMaps(namespace).
				Delete(ctx, "loft-agent-controller", metav1.DeleteOptions{})
		},
		func() error {
			return kubeClient.CoreV1().
				ConfigMaps(namespace).
				Delete(ctx, "loft-applied-defaults", metav1.DeleteOptions{})
		},
	)
}

func resolveReleaseName(
	ctx context.Context,
	kubeClient kubernetes.Interface,
	namespace string,
) (string, error) {
	releaseName := config.PlatformReleaseName
	deploy, err := kubeClient.AppsV1().
		Deployments(namespace).
		Get(ctx, defaultDeploymentName, metav1.GetOptions{})
	if err != nil && !kerrors.IsNotFound(err) {
		return "", err
	} else if deploy != nil && deploy.Labels != nil && deploy.Labels["release"] != "" {
		releaseName = deploy.Labels["release"]
	}

	return releaseName, nil
}

func deleteIgnoreNotFound(deletes ...func() error) error {
	for _, del := range deletes {
		if err := del(); err != nil && !kerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

func deleteUser(ctx context.Context, restConfig *rest.Config, name string) error {
	devsyClient, err := devsyclientset.NewForConfig(restConfig)
	if err != nil {
		return err
	}

	users := devsyClient.StorageV1().Users()
	user, err := users.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		// Ignore lookup errors during uninstall.
		return nil
	}

	err = clearUserFinalizers(ctx, users, user)
	if kerrors.IsConflict(err) {
		return deleteUser(ctx, restConfig, name)
	}
	if err != nil {
		return err
	}

	return deleteIgnoreNotFound(func() error {
		return users.Delete(ctx, name, metav1.DeleteOptions{})
	})
}

func clearUserFinalizers(
	ctx context.Context,
	users storageclientv1.UserInterface,
	user *storagev1.User,
) error {
	if len(user.Finalizers) == 0 {
		return nil
	}

	user.Finalizers = nil
	_, err := users.Update(ctx, user, metav1.UpdateOptions{})
	return err
}
