package platformlist

import (
	"context"
	"fmt"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/pkg/platform/client"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Projects(ctx context.Context, client client.Client) (*managementv1.ProjectList, error) {
	managementClient, err := client.Management()
	if err != nil {
		return nil, err
	}

	projectList, err := managementClient.Devsy().
		ManagementV1().
		Projects().
		List(ctx, metav1.ListOptions{})
	if err != nil {
		return projectList, fmt.Errorf("list projects: %w", err)
	} else if len(projectList.Items) == 0 {
		return projectList, fmt.Errorf(
			"you don't have access to any projects, make sure you have at least access to 1 project",
		)
	}

	return projectList, nil
}
