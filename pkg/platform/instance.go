package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	devsyhttp "github.com/devsy-org/devsy/pkg/http"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/kube"
	"github.com/devsy-org/devsy/pkg/platform/project"
	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type WorkspaceInfo struct {
	ID          string
	UID         string
	ProjectName string
}

func GetWorkspaceInfoFromEnv() (*WorkspaceInfo, error) {
	workspaceInfo := &WorkspaceInfo{}
	// get workspace id
	workspaceID := os.Getenv(WorkspaceIDEnv)
	if workspaceID == "" {
		return nil, fmt.Errorf("%s is missing in environment", WorkspaceIDEnv)
	}
	workspaceInfo.ID = workspaceID

	// get workspace uid
	workspaceUID := os.Getenv(WorkspaceUIDEnv)
	if workspaceUID == "" {
		return nil, fmt.Errorf("%s is missing in environment", WorkspaceUIDEnv)
	}
	workspaceInfo.UID = workspaceUID

	// get project
	projectName := os.Getenv(ProjectEnv)
	if projectName == "" {
		return nil, fmt.Errorf("%s is missing in environment", ProjectEnv)
	}
	workspaceInfo.ProjectName = projectName

	return workspaceInfo, nil
}

// FindInstanceOptions configures how to find a DevsyWorkspaceInstance.
type FindInstanceOptions struct {
	// UID searches for an instance by its UID label. Takes precedence over Name.
	UID string
	// Name searches for an instance by its name. Only used if UID is empty.
	Name string
	// Namespace specifies the namespace to search in. If empty and ProjectName is set,
	// the project namespace is used. If both are empty, UID lookup searches all namespaces.
	// Name lookup requires Namespace or ProjectName to avoid ambiguous cross-namespace matches.
	Namespace string
	// ProjectName converts to a project namespace. Ignored if Namespace is explicitly set.
	ProjectName string
}

// resolveNamespace determines the namespace to use based on options.
func resolveNamespace(opts FindInstanceOptions) string {
	if opts.Namespace != "" {
		return opts.Namespace
	}
	if opts.ProjectName != "" {
		return project.ProjectNamespace(opts.ProjectName)
	}
	return ""
}

// findInstanceByUID searches for an instance using its UID label.
func findInstanceByUID(
	ctx context.Context,
	managementClient kube.Interface,
	uid string,
	namespace string,
) (*managementv1.DevsyWorkspaceInstance, error) {
	listOpts := metav1.ListOptions{
		LabelSelector: storagev1.DevsyWorkspaceUIDLabel + "=" + uid,
	}
	workspaceList, err := managementClient.Devsy().ManagementV1().
		DevsyWorkspaceInstances(namespace).List(ctx, listOpts)
	if err != nil {
		return nil, err
	}
	if len(workspaceList.Items) == 0 {
		return nil, nil
	}
	return &workspaceList.Items[0], nil
}

// findInstanceByName searches for an instance using its name.
func findInstanceByName(
	ctx context.Context,
	managementClient kube.Interface,
	name string,
	namespace string,
) (*managementv1.DevsyWorkspaceInstance, error) {
	workspace, err := managementClient.Devsy().ManagementV1().
		DevsyWorkspaceInstances(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if kerrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return workspace, nil
}

// FindInstance finds a DevsyWorkspaceInstance using the provided options.
// Either UID or Name must be specified. If neither is provided, returns an error.
func FindInstance(
	ctx context.Context,
	baseClient client.Client,
	opts FindInstanceOptions,
) (*managementv1.DevsyWorkspaceInstance, error) {
	managementClient, err := baseClient.Management()
	if err != nil {
		return nil, fmt.Errorf("create management client: %w", err)
	}

	namespace := resolveNamespace(opts)

	if opts.UID != "" {
		return findInstanceByUID(ctx, managementClient, opts.UID, namespace)
	}

	if opts.Name != "" {
		if namespace == metav1.NamespaceAll {
			return nil, fmt.Errorf(
				"the Namespace or ProjectName must be specified when searching by Name",
			)
		}
		return findInstanceByName(ctx, managementClient, opts.Name, namespace)
	}

	return nil, fmt.Errorf("either UID or Name must be specified in FindInstanceOptions")
}

func OptionsFromEnv(name string) url.Values {
	options := os.Getenv(name)
	if options != "" {
		return url.Values{
			"options": []string{options},
		}
	}

	return nil
}

func DialInstance(
	baseClient client.Client,
	workspace *managementv1.DevsyWorkspaceInstance,
	subResource string,
	values url.Values,
) (*websocket.Conn, error) {
	restConfig, err := baseClient.ManagementConfig()
	if err != nil {
		return nil, err
	}

	host := restConfig.Host
	parsedURL, _ := url.Parse(host)
	if parsedURL != nil && parsedURL.Host != "" {
		host = parsedURL.Host
	}
	log.Debugf("Connect to workspace using host: %s", host)

	devsyURL := "wss://" + host + "/kubernetes/management/apis/management.devsy.sh/v1/namespaces/" +
		workspace.Namespace + "/devsyworkspaceinstances/" + workspace.Name + "/" + subResource
	if len(values) > 0 {
		devsyURL += "?" + values.Encode()
	}

	// the bearer token below is only sent to a verified server, unless the
	// login was made with --insecure or DEVSY_INSECURE_TLS is set
	tlsConfig := devsyhttp.TLSConfig(restConfig.Insecure || devsyhttp.InsecureTLSEnabled())
	dialer := websocket.Dialer{
		TLSClientConfig:  tlsConfig,
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: 45 * time.Second,
	}

	conn, response, err := dialer.Dial(devsyURL, map[string][]string{
		"Authorization": {"Bearer " + restConfig.BearerToken},
	})
	if err != nil {
		if response != nil {
			out, _ := io.ReadAll(response.Body)
			headers, _ := json.Marshal(response.Header)
			return nil, fmt.Errorf(
				"%s: error dialing websocket %s (code %d): headers - %s, error -: %w",
				string(out), devsyURL, response.StatusCode, string(headers), err,
			)
		}

		return nil, fmt.Errorf("error dialing websocket %s: %w", devsyURL, err)
	}

	return conn, nil
}

// UpdateInstance diffs two versions of a DevsyWorkspaceInstance, applies changes via a patch to reduce conflicts.
// Afterwards it waits until the instance is ready to be used.
func UpdateInstance(
	ctx context.Context,
	client client.Client,
	oldInstance *managementv1.DevsyWorkspaceInstance,
	newInstance *managementv1.DevsyWorkspaceInstance,
) (*managementv1.DevsyWorkspaceInstance, error) {
	managementClient, err := client.Management()
	if err != nil {
		return nil, err
	}

	// we don't want to patch status or metadata
	newInstance = newInstance.DeepCopy()
	newInstance.Status = oldInstance.Status
	newInstance.ObjectMeta = oldInstance.ObjectMeta
	newInstance.TypeMeta = oldInstance.TypeMeta

	// create a patch from the old instance
	patch := ctrlclient.MergeFrom(oldInstance)
	data, err := patch.Data(newInstance)
	if err != nil {
		return nil, err
	} else if len(data) == 0 || string(data) == "{}" {
		return newInstance, nil
	}

	res, err := managementClient.Devsy().ManagementV1().
		DevsyWorkspaceInstances(oldInstance.GetNamespace()).
		Patch(ctx, oldInstance.GetName(), patch.Type(), data, metav1.PatchOptions{})
	if err != nil {
		return nil, fmt.Errorf("patch workspace instance: %w (patch: %s)", err, string(data))
	}

	return WaitForInstance(ctx, client, res)
}

func WaitForInstance(
	ctx context.Context,
	client client.Client,
	instance *managementv1.DevsyWorkspaceInstance,
) (*managementv1.DevsyWorkspaceInstance, error) {
	managementClient, err := client.Management()
	if err != nil {
		return nil, err
	}

	var updatedInstance *managementv1.DevsyWorkspaceInstance
	// we need to wait until instance is scheduled
	poll := func(ctx context.Context) (bool, error) {
		fetched, ready, pollErr := getInstanceIfReady(ctx, managementClient, instance)
		if pollErr != nil {
			return false, pollErr
		}
		updatedInstance = fetched
		return ready, nil
	}

	err = wait.PollUntilContextTimeout(ctx, time.Second, 30*time.Second, true, poll)
	if err != nil {
		return nil, waitForInstanceTimeoutError(updatedInstance, err)
	}

	return updatedInstance, nil
}

func getInstanceIfReady(
	ctx context.Context,
	managementClient kube.Interface,
	instance *managementv1.DevsyWorkspaceInstance,
) (*managementv1.DevsyWorkspaceInstance, bool, error) {
	updatedInstance, err := managementClient.Devsy().ManagementV1().
		DevsyWorkspaceInstances(instance.GetNamespace()).
		Get(ctx, instance.GetName(), metav1.GetOptions{})
	if err != nil {
		return nil, false, err
	}

	return updatedInstance, instanceReady(updatedInstance), nil
}

func instanceReady(updatedInstance *managementv1.DevsyWorkspaceInstance) bool {
	name := updatedInstance.GetName()
	status := updatedInstance.Status

	if !isReady(updatedInstance) {
		log.Debugf(
			"Workspace %s is in phase %s, waiting until its ready",
			name,
			status.Phase,
		)
		return false
	}

	if !isTemplateSynced(updatedInstance) {
		log.Debugf("Workspace template is not ready yet")
		for _, cond := range updatedInstance.Status.Conditions {
			if cond.Status != corev1.ConditionTrue {
				log.Debugf(
					"%s is %s (%s): %s",
					cond.Type,
					cond.Status,
					cond.Reason,
					cond.Message,
				)
			}
		}
		return false
	}

	log.Debugf("Workspace %s is ready", name)
	return true
}

func waitForInstanceTimeoutError(
	updatedInstance *managementv1.DevsyWorkspaceInstance,
	err error,
) error {
	if updatedInstance == nil {
		return fmt.Errorf("timed out waiting for workspace to get ready: %w", err)
	}

	// let's build a proper error message here
	var msg strings.Builder
	msg.WriteString("Timed out waiting for workspace to get ready \n\n ")
	// basic status
	fmt.Fprintf(&msg, "ready: %t\n", isReady(updatedInstance))
	fmt.Fprintf(&msg, "template synced: %t\n", isTemplateSynced(updatedInstance))
	msg.WriteString("\n")

	// CRD conditions
	msg.WriteString("Conditions:\n")
	for _, cond := range updatedInstance.Status.Conditions {
		fmt.Fprintf(&msg, "%s is %s (%s): %s\n",
			cond.Type,
			cond.Status,
			cond.Reason,
			cond.Message)
	}
	msg.WriteString("\n")

	// error message, usually context timeout
	fmt.Fprintf(&msg, "Error: %s", err.Error())

	return errors.New(msg.String())
}

func isReady(workspace *managementv1.DevsyWorkspaceInstance) bool {
	// Sleeping is considered ready in this context. The workspace will be woken up as soon as we connect to it
	if workspace.Status.Phase == storagev1.InstanceSleeping {
		return true
	}

	return workspace.Status.Phase == storagev1.InstanceReady
}

func isTemplateSynced(workspace *managementv1.DevsyWorkspaceInstance) bool {
	// We're still waiting for the sync to happen
	// The controller will remove this field once it's done syncing
	if workspace.Spec.TemplateRef != nil && workspace.Spec.TemplateRef.SyncOnce {
		return false
	}

	for _, condition := range workspace.Status.Conditions {
		if condition.Type == storagev1.InstanceTemplateResolved {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}

// TemplateUpdateRequired reports whether a platform workspace instance needs
// its template to be resolved or synced with newer template changes.
func TemplateUpdateRequired(instance *managementv1.DevsyWorkspaceInstance) bool {
	var templateResolved, templateChangesAvailable bool
	for _, condition := range instance.Status.Conditions {
		if condition.Type == storagev1.InstanceTemplateResolved {
			templateResolved = condition.Status == corev1.ConditionTrue
			continue
		}

		if condition.Type == storagev1.InstanceTemplateSynced {
			templateChangesAvailable = condition.Status == corev1.ConditionFalse &&
				condition.Reason == "TemplateChangesAvailable"
			continue
		}
	}

	return !templateResolved || templateChangesAvailable
}
