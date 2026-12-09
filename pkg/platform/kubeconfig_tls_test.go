package platform

import (
	"context"
	"testing"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	devsyfake "github.com/devsy-org/api/pkg/clientset/versioned/fake"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/kube"
	"github.com/devsy-org/devsy/pkg/platform/project"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	tlsTestNamespace = "loft-p-default"
	tlsTestName      = "target"
	tlsTestCluster   = "host-cluster"
)

// tlsTestPlatformClient provides Config, Self and Management only.
type tlsTestPlatformClient struct {
	client.Client
	config     *client.Config
	management *instanceOpsKubeClient
}

func (c *tlsTestPlatformClient) Config() *client.Config { return c.config }

func (c *tlsTestPlatformClient) Self() *managementv1.Self {
	self := &managementv1.Self{}
	self.Status.User = &managementv1.UserInfo{}
	return self
}

func (c *tlsTestPlatformClient) Management() (kube.Interface, error) {
	return c.management, nil
}

// newTLSTestClient serves one space and one virtual cluster whose host cluster
// either has a direct cluster endpoint annotation or not.
func newTLSTestClient(config *client.Config, direct bool) *tlsTestPlatformClient {
	annotations := map[string]string{}
	if direct {
		annotations[DirectClusterEndpoint] = "cluster.example.test"
	}
	devsy := devsyfake.NewSimpleClientset()
	respond := func(resource string, obj runtime.Object) {
		devsy.PrependReactor("*", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, obj, nil
		})
	}
	spaceInstance := &managementv1.SpaceInstance{
		ObjectMeta: tlsObjectMeta(tlsTestName, tlsTestNamespace, nil),
	}
	spaceInstance.Spec.ClusterRef.Cluster = tlsTestCluster
	vclusterInstance := &managementv1.VirtualClusterInstance{
		ObjectMeta: tlsObjectMeta(tlsTestName, tlsTestNamespace, nil),
	}
	vclusterInstance.Spec.ClusterRef.Cluster = tlsTestCluster
	respond("spaceinstances", spaceInstance)
	respond("virtualclusterinstances", vclusterInstance)
	respond("projects", &managementv1.ProjectClusters{Clusters: []managementv1.Cluster{{
		ObjectMeta: tlsObjectMeta(tlsTestCluster, "", annotations),
	}}})
	respond("directclusterendpointtokens", &managementv1.DirectClusterEndpointToken{})
	respond("ownedaccesskeys", &managementv1.OwnedAccessKey{})

	return &tlsTestPlatformClient{
		config:     config,
		management: &instanceOpsKubeClient{devsy: devsy},
	}
}

func tlsObjectMeta(name, namespace string, annotations map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations}
}

func tlsOptInConfig(insecure bool) *client.Config {
	config := client.NewConfig()
	config.Host = "https://platform.example.test"
	config.SetInsecure(insecure)
	return config
}

func legacyInsecureConfig() *client.Config {
	config := client.NewConfig()
	config.Host = "https://platform.example.test"
	config.Insecure = true // older versions stored this on every login
	return config
}

func clusterInsecure(t *testing.T, cfg *clientcmdapi.Config, err error) bool {
	t.Helper()
	require.NoError(t, err)
	require.Len(t, cfg.Clusters, 1)
	for _, cluster := range cfg.Clusters {
		return cluster.InsecureSkipTLSVerify
	}
	return false
}

// Every kube config built from newKubeConfig must verify the endpoint unless
// the stored login carries the explicit opt-in.
func TestKubeConfigTLSFollowsLoginOptIn(t *testing.T) {
	project.SetProjectNamespacePrefix(project.DefaultProjectNamespacePrefix)
	logins := map[string]struct {
		config   func() *client.Config
		insecure bool
	}{
		"verified login verifies": {
			func() *client.Config { return tlsOptInConfig(false) },
			false,
		},
		"explicit opt-in skips verification": {
			func() *client.Config { return tlsOptInConfig(true) },
			true,
		},
		"legacy insecure without marker verifies": {legacyInsecureConfig, false},
	}
	paths := map[string]struct {
		direct bool
		build  func(context.Context, client.Client) (*clientcmdapi.Config, error)
	}{
		"space direct endpoint": {
			true,
			func(ctx context.Context, c client.Client) (*clientcmdapi.Config, error) {
				return kubeConfigForSpaceInstance(ctx, c, tlsTestName, tlsTestNamespace)
			},
		},
		"space access key": {
			false,
			func(ctx context.Context, c client.Client) (*clientcmdapi.Config, error) {
				return kubeConfigForSpaceInstance(ctx, c, tlsTestName, tlsTestNamespace)
			},
		},
		"virtual cluster direct endpoint": {
			true,
			func(ctx context.Context, c client.Client) (*clientcmdapi.Config, error) {
				return kubeConfigForVirtualClusterInstance(ctx, c, tlsTestName, tlsTestNamespace)
			},
		},
		"virtual cluster access key": {
			false,
			func(ctx context.Context, c client.Client) (*clientcmdapi.Config, error) {
				return kubeConfigForVirtualClusterInstance(ctx, c, tlsTestName, tlsTestNamespace)
			},
		},
	}
	for pathName, path := range paths {
		for loginName, login := range logins {
			t.Run(pathName+"/"+loginName, func(t *testing.T) {
				c := newTLSTestClient(login.config(), path.direct)
				cfg, err := path.build(context.Background(), c)
				require.Equal(t, login.insecure, clusterInsecure(t, cfg, err))
			})
		}
	}
}
