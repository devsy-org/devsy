package platform

import (
	"context"
	"fmt"
	"strings"
	"time"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/devsy-org/api/pkg/devsy"
	devsyhttp "github.com/devsy-org/devsy/pkg/http"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/kube"
	"github.com/devsy-org/devsy/pkg/platform/project"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

var configTTL time.Duration = time.Hour * 24 * 90 // 90 days

// NewInstanceKubeConfig creates a KubeConfig (clientcmdapi.Config) based for either a space instance or virtual cluster
// instance.
// We return the config as byte slice to ensure correct handling and formatting through the `clientcmd` methods.
func NewInstanceKubeConfig(
	ctx context.Context,
	platformOptions *devsy.PlatformOptions,
) ([]byte, error) {
	if platformOptions == nil || platformOptions.Kubernetes == nil {
		return nil, nil
	}

	skip, err := validateKubeConfigOptions(platformOptions)
	if err != nil {
		return nil, err
	}
	if skip {
		return nil, nil
	}

	k8sOpts := platformOptions.Kubernetes
	clientConfig := client.NewConfig()
	clientConfig.AccessKey = platformOptions.UserAccessKey
	clientConfig.Host = "https://" + platformOptions.PlatformHost
	clientConfig.SetInsecure(devsyhttp.InsecureTLSEnabled())
	baseClient := client.NewClientFromConfig(clientConfig)
	if err := baseClient.RefreshSelf(ctx); err != nil {
		return nil, fmt.Errorf("refresh self: %w", err)
	}

	kubeConfig, err := kubeConfigForTarget(ctx, baseClient, k8sOpts)
	if err != nil {
		return nil, err
	}

	return clientcmd.Write(*kubeConfig)
}

func validateKubeConfigOptions(platformOptions *devsy.PlatformOptions) (bool, error) {
	if platformOptions.UserAccessKey == "" {
		return false, fmt.Errorf("user access key missing")
	}
	if platformOptions.PlatformHost == "" {
		return false, fmt.Errorf("platform host is missing")
	}
	k8sOpts := platformOptions.Kubernetes
	if k8sOpts.SpaceName == "" && k8sOpts.VirtualClusterName == "" {
		// nothing to do here
		return true, nil
	}
	if k8sOpts.SpaceName != "" && k8sOpts.VirtualClusterName != "" {
		return false, fmt.Errorf("cannot use virtual cluster and space instance together")
	}
	if k8sOpts.Namespace == "" {
		return false, fmt.Errorf("namespace missing")
	}

	return false, nil
}

func kubeConfigForTarget(
	ctx context.Context,
	baseClient client.Client,
	k8sOpts *devsy.Kubernetes,
) (*clientcmdapi.Config, error) {
	if k8sOpts.SpaceName != "" {
		return kubeConfigForSpaceInstance(ctx, baseClient, k8sOpts.SpaceName, k8sOpts.Namespace)
	}

	return kubeConfigForVirtualClusterInstance(
		ctx,
		baseClient,
		k8sOpts.VirtualClusterName,
		k8sOpts.Namespace,
	)
}

func kubeConfigForSpaceInstance(
	ctx context.Context,
	baseClient client.Client,
	spaceInstanceName string,
	namespace string,
) (*clientcmdapi.Config, error) {
	projectName := project.ProjectFromNamespace(namespace)
	managementClient, err := baseClient.Management()
	if err != nil {
		return nil, err
	}

	spaceInstance, err := managementClient.Devsy().
		ManagementV1().
		SpaceInstances(namespace).
		Get(ctx, spaceInstanceName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get space instance: %w", err)
	}

	// find cluster by clusterRef
	hostCluster, err := findHostCluster(ctx, baseClient, projectName, spaceInstance.Spec.ClusterRef)
	if err != nil {
		return nil, fmt.Errorf("find host cluster: %w", err)
	}

	scope := &storagev1.AccessKeyScope{
		Spaces: []storagev1.AccessKeyScopeSpace{{
			Project: projectName,
			Space:   spaceInstance.Name,
		}},
	}
	ttl := int64(configTTL.Seconds())

	// direct cluster access?
	if hostCluster.GetAnnotations()[DirectClusterEndpoint] != "" {
		return directClusterEndpointKubeConfigForSpace(directClusterEndpointForSpaceParams{
			ctx:              ctx,
			managementClient: managementClient,
			scope:            scope,
			ttl:              ttl,
			hostCluster:      hostCluster,
			projectName:      projectName,
			spaceInstance:    spaceInstance,
			insecure:         baseClient.Config().SkipTLSVerify(),
		})
	}

	// access through management cluster + access key
	return kubeConfigViaAccessKey(accessKeyKubeConfigParams{
		ctx:              ctx,
		baseClient:       baseClient,
		managementClient: managementClient,
		scope:            scope,
		ttl:              ttl,
		displayName: fmt.Sprintf(
			"Kube Config for Space %s/%s",
			spaceInstance.Namespace,
			spaceInstance.Name,
		),
		resourceType:        "space",
		projectName:         projectName,
		resourceName:        spaceInstance.Name,
		clusterRefNamespace: spaceInstance.Spec.ClusterRef.Namespace,
	})
}

type directClusterEndpointForSpaceParams struct {
	ctx              context.Context
	managementClient kube.Interface
	scope            *storagev1.AccessKeyScope
	ttl              int64
	hostCluster      managementv1.Cluster
	projectName      string
	spaceInstance    *managementv1.SpaceInstance
	insecure         bool
}

func directClusterEndpointKubeConfigForSpace(
	p directClusterEndpointForSpaceParams,
) (*clientcmdapi.Config, error) {
	token, err := createDirectClusterEndpointToken(p.ctx, p.managementClient, p.scope, p.ttl)
	if err != nil {
		return nil, err
	}

	directClusterEndpoint := p.hostCluster.GetAnnotations()[DirectClusterEndpoint]
	host := fmt.Sprintf(
		"https://%s/kubernetes/project/%s/space/%s",
		directClusterEndpoint,
		p.projectName,
		p.spaceInstance.Name,
	)

	return newKubeConfig(
		host,
		token,
		p.spaceInstance.Spec.ClusterRef.Namespace,
		p.insecure,
	), nil
}

type accessKeyKubeConfigParams struct {
	ctx                 context.Context
	baseClient          client.Client
	managementClient    kube.Interface
	scope               *storagev1.AccessKeyScope
	ttl                 int64
	displayName         string
	resourceType        string
	projectName         string
	resourceName        string
	clusterRefNamespace string
}

// kubeConfigViaAccessKey builds a kube config authenticated via a
// management-cluster-scoped OwnedAccessKey, used when no direct cluster
// endpoint is available.
func kubeConfigViaAccessKey(p accessKeyKubeConfigParams) (*clientcmdapi.Config, error) {
	key := &managementv1.OwnedAccessKey{
		Spec: managementv1.OwnedAccessKeySpec{
			AccessKeySpec: storagev1.AccessKeySpec{
				User:        p.baseClient.Self().Status.User.Name,
				Scope:       p.scope,
				TTL:         p.ttl,
				DisplayName: p.displayName,
			},
		},
	}
	ownedAccessKey, err := p.managementClient.Devsy().
		ManagementV1().
		OwnedAccessKeys().
		Create(p.ctx, key, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("create access key: %w", err)
	}
	hostName := strings.TrimPrefix(
		strings.TrimPrefix(p.baseClient.Config().Host, "https://"),
		"https://",
	)
	host := fmt.Sprintf(
		"https://%s/kubernetes/project/%s/%s/%s",
		hostName,
		p.projectName,
		p.resourceType,
		p.resourceName,
	)

	return newKubeConfig(
		host,
		ownedAccessKey.Spec.Key,
		p.clusterRefNamespace,
		p.baseClient.Config().SkipTLSVerify(),
	), nil
}

func kubeConfigForVirtualClusterInstance(
	ctx context.Context,
	baseClient client.Client,
	virtualClusterInstanceName string,
	namespace string,
) (*clientcmdapi.Config, error) {
	projectName := project.ProjectFromNamespace(namespace)
	managementClient, err := baseClient.Management()
	if err != nil {
		return nil, err
	}

	virtualClusterInstance, err := managementClient.Devsy().
		ManagementV1().
		VirtualClusterInstances(namespace).
		Get(ctx, virtualClusterInstanceName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get virtual cluster instance: %w", err)
	}

	req := newVClusterKubeConfigRequest(ctx, newVClusterKubeConfigRequestParams{
		managementClient:       managementClient,
		namespace:              namespace,
		projectName:            projectName,
		virtualClusterInstance: virtualClusterInstance,
		insecure:               baseClient.Config().SkipTLSVerify(),
	})

	cfg, handled, err := directVirtualClusterKubeConfig(ctx, directVirtualClusterKubeConfigParams{
		baseClient:             baseClient,
		projectName:            projectName,
		virtualClusterInstance: virtualClusterInstance,
		req:                    req,
	})
	if handled || err != nil {
		return cfg, err
	}

	// access through management cluster + access key
	return kubeConfigViaAccessKey(accessKeyKubeConfigParams{
		ctx:              ctx,
		baseClient:       baseClient,
		managementClient: managementClient,
		scope:            req.scope,
		ttl:              req.ttl,
		displayName: fmt.Sprintf(
			"Kube Config for Virtual Cluster %s/%s",
			virtualClusterInstance.Namespace,
			virtualClusterInstance.Name,
		),
		resourceType:        "virtualcluster",
		projectName:         projectName,
		resourceName:        virtualClusterInstance.Name,
		clusterRefNamespace: virtualClusterInstance.Spec.ClusterRef.Namespace,
	})
}

type newVClusterKubeConfigRequestParams struct {
	managementClient       kube.Interface
	namespace              string
	projectName            string
	virtualClusterInstance *managementv1.VirtualClusterInstance
	insecure               bool
}

// newVClusterKubeConfigRequest builds the scoped request shared by the
// direct-ingress, direct-cluster-endpoint, and access-key kube config paths.
func newVClusterKubeConfigRequest(
	ctx context.Context,
	p newVClusterKubeConfigRequestParams,
) vClusterKubeConfigRequest {
	scope := &storagev1.AccessKeyScope{
		VirtualClusters: []storagev1.AccessKeyScopeVirtualCluster{{
			Project:        p.projectName,
			VirtualCluster: p.virtualClusterInstance.Name,
		}},
	}

	return vClusterKubeConfigRequest{
		ctx:              ctx,
		managementClient: p.managementClient,
		namespace:        p.namespace,
		projectName:      p.projectName,
		scope:            scope,
		ttl:              int64(configTTL.Seconds()),
		instance:         p.virtualClusterInstance,
		insecure:         p.insecure,
	}
}

type directVirtualClusterKubeConfigParams struct {
	baseClient             client.Client
	projectName            string
	virtualClusterInstance *managementv1.VirtualClusterInstance
	req                    vClusterKubeConfigRequest
}

// directVirtualClusterKubeConfig resolves a kube config via direct ingress
// or a direct cluster endpoint, if either is available for this virtual
// cluster. handled reports whether one of those paths applied; if not, the
// caller should fall back to access-key-based config.
func directVirtualClusterKubeConfig(
	ctx context.Context,
	p directVirtualClusterKubeConfigParams,
) (cfg *clientcmdapi.Config, handled bool, err error) {
	// direct virtual cluster ingress access?
	virtualCluster := p.virtualClusterInstance.Status.VirtualCluster
	if virtualCluster != nil && virtualCluster.AccessPoint.Ingress.Enabled {
		cfg, err = directIngressKubeConfig(p.req)
		return cfg, true, err
	}

	// find cluster by clusterRef
	hostCluster, err := findHostCluster(
		ctx,
		p.baseClient,
		p.projectName,
		p.virtualClusterInstance.Spec.ClusterRef.ClusterRef,
	)
	if err != nil {
		return nil, true, fmt.Errorf("find host cluster: %w", err)
	}

	// direct cluster access?
	if hostCluster.GetAnnotations()[DirectClusterEndpoint] != "" {
		cfg, err = directClusterEndpointKubeConfig(p.req, hostCluster)
		return cfg, true, err
	}

	return nil, false, nil
}

type vClusterKubeConfigRequest struct {
	ctx              context.Context
	managementClient kube.Interface
	namespace        string
	projectName      string
	scope            *storagev1.AccessKeyScope
	ttl              int64
	instance         *managementv1.VirtualClusterInstance
	insecure         bool
}

func directIngressKubeConfig(req vClusterKubeConfigRequest) (*clientcmdapi.Config, error) {
	certTTL := int32(req.ttl) // #nosec G115 -- ttl from fixed 90-day constant, no overflow
	config := &managementv1.VirtualClusterInstanceKubeConfig{
		Spec: managementv1.VirtualClusterInstanceKubeConfigSpec{
			CertificateTTL: &certTTL,
		},
	}
	directVirtualClusterKubeConfig, err := req.managementClient.Devsy().
		ManagementV1().
		VirtualClusterInstances(req.namespace).
		GetKubeConfig(req.ctx, req.instance.Name, config, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("get virtual cluster kube config: %w", err)
	}

	kubeConfig, err := clientcmd.Load([]byte(directVirtualClusterKubeConfig.Status.KubeConfig))
	if err != nil {
		return nil, err
	}

	return kubeConfig, nil
}

func directClusterEndpointKubeConfig(
	req vClusterKubeConfigRequest,
	hostCluster managementv1.Cluster,
) (*clientcmdapi.Config, error) {
	token, err := createDirectClusterEndpointToken(
		req.ctx,
		req.managementClient,
		req.scope,
		req.ttl,
	)
	if err != nil {
		return nil, err
	}

	directClusterEndpoint := hostCluster.GetAnnotations()[DirectClusterEndpoint]
	host := fmt.Sprintf(
		"https://%s/kubernetes/project/%s/virtualcluster/%s",
		directClusterEndpoint,
		req.projectName,
		req.instance.Name,
	)

	return newKubeConfig(
		host,
		token,
		req.instance.Spec.ClusterRef.Namespace,
		req.insecure,
	), nil
}

func createDirectClusterEndpointToken(
	ctx context.Context,
	managementClient kube.Interface,
	scope *storagev1.AccessKeyScope,
	ttl int64,
) (string, error) {
	tok := &managementv1.DirectClusterEndpointToken{
		Spec: managementv1.DirectClusterEndpointTokenSpec{
			Scope: scope,
			TTL:   ttl,
		},
	}
	created, err := managementClient.Devsy().
		ManagementV1().
		DirectClusterEndpointTokens().
		Create(ctx, tok, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("create direct cluster endpoint token: %w", err)
	}
	return created.Status.Token, nil
}

func findHostCluster(
	ctx context.Context,
	baseClient client.Client,
	projectName string,
	clusterRef storagev1.ClusterRef,
) (managementv1.Cluster, error) {
	managementClient, err := baseClient.Management()
	if err != nil {
		return managementv1.Cluster{}, err
	}
	projectClusters, err := managementClient.Devsy().
		ManagementV1().
		Projects().
		ListClusters(ctx, projectName, metav1.GetOptions{})
	if err != nil {
		return managementv1.Cluster{}, fmt.Errorf("get project clusters: %w", err)
	}

	for _, cluster := range projectClusters.Clusters {
		if clusterRef.Cluster == cluster.GetName() {
			return cluster, nil
		}
	}

	return managementv1.Cluster{}, nil
}

// newKubeConfig builds the kube config for a platform proxied cluster endpoint.
// insecure skips certificate verification and must only come from an explicit
// user opt-in (client.Config.SkipTLSVerify).
func newKubeConfig(host, token, namespace string, insecure bool) *clientcmdapi.Config {
	contextName := "loft"
	kubeConfig := clientcmdapi.NewConfig()
	kubeConfig.Contexts = map[string]*clientcmdapi.Context{
		contextName: {
			Cluster:   contextName,
			AuthInfo:  contextName,
			Namespace: namespace,
		},
	}
	kubeConfig.Clusters = map[string]*clientcmdapi.Cluster{
		contextName: {
			Server:                host,
			InsecureSkipTLSVerify: insecure,
		},
	}
	kubeConfig.AuthInfos = map[string]*clientcmdapi.AuthInfo{
		contextName: {
			Token: token,
		},
	}
	kubeConfig.CurrentContext = contextName

	return kubeConfig
}
