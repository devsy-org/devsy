package platformlist

import (
	"context"
	"fmt"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/pkg/platform/client"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Clusters(
	ctx context.Context,
	client client.Client,
	projectName string,
) (*managementv1.ProjectClusters, error) {
	managementClient, err := client.Management()
	if err != nil {
		return nil, err
	}

	clustersList, err := managementClient.Devsy().
		ManagementV1().
		Projects().
		ListClusters(ctx, projectName, metav1.GetOptions{})
	if err != nil {
		return clustersList, fmt.Errorf("list clusters: %w", err)
	}

	return clustersList, nil
}
