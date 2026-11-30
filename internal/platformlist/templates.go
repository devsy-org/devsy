package platformlist

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Templates(
	ctx context.Context,
	client client.Client,
	projectName string,
) (*managementv1.ProjectTemplates, error) {
	managementClient, err := client.Management()
	if err != nil {
		return nil, err
	}

	templateList, err := managementClient.Devsy().
		ManagementV1().
		Projects().
		ListTemplates(ctx, projectName, metav1.GetOptions{})
	if err != nil {
		return templateList, fmt.Errorf("list templates: %w", err)
	} else if len(templateList.DevsyWorkspaceTemplates) == 0 {
		return templateList, fmt.Errorf(
			"seems like there is no template allowed in project %s, "+
				"make sure to at least have a single template available",
			projectName,
		)
	}

	return templateList, nil
}

func FindTemplate(
	ctx context.Context,
	managementClient kube.Interface,
	projectName, templateName string,
) (*managementv1.DevsyWorkspaceTemplate, error) {
	templateList, err := managementClient.Devsy().
		ManagementV1().
		Projects().
		ListTemplates(ctx, projectName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	} else if len(templateList.DevsyWorkspaceTemplates) == 0 {
		return nil, fmt.Errorf(
			"seems like there is no Devsy template allowed in project %s, "+
				"make sure to at least have a single template available",
			projectName,
		)
	}

	// find template
	var template *managementv1.DevsyWorkspaceTemplate
	for _, workspaceTemplate := range templateList.DevsyWorkspaceTemplates {
		if workspaceTemplate.Name == templateName {
			t := workspaceTemplate
			template = &t
			break
		}
	}
	if template == nil {
		return nil, fmt.Errorf("couldn't find template %s", templateName)
	}

	return template, nil
}

func GetTemplateParameters(
	template *managementv1.DevsyWorkspaceTemplate,
	templateVersion string,
) ([]storagev1.AppParameter, error) {
	if templateVersion == "latest" {
		templateVersion = ""
	}

	if templateVersion == "" {
		latestVersion := GetLatestVersion(template)
		if latestVersion == nil {
			return nil, fmt.Errorf("couldn't find any version in template")
		}

		return latestVersion.(*storagev1.DevsyWorkspaceTemplateVersion).Parameters, nil
	}

	_, latestMatched, err := GetLatestMatchedVersion(template, templateVersion)
	if err != nil {
		return nil, err
	} else if latestMatched == nil {
		return nil, fmt.Errorf("couldn't find any matching version to %s", templateVersion)
	}

	return latestMatched.(*storagev1.DevsyWorkspaceTemplateVersion).Parameters, nil
}

var replaceRegEx = regexp.MustCompile("[^a-zA-Z0-9]+")

func VariableToEnvironmentVariable(variable string) string {
	return "TEMPLATE_OPTION_" + strings.ToUpper(replaceRegEx.ReplaceAllString(variable, "_"))
}
