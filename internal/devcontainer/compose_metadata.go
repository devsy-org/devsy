package devcontainer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const (
	composeContractLabel       = pkgconfig.ComposeContractLabel
	composeRecreateGuidance    = "rerun workspace up with the original configuration and --recreate"
	composeProjectNameGuidance = "choose a distinct Compose project name"
)

type composeContract struct {
	Version   int    `json:"version"`
	Workspace string `json:"workspace"`
	Image     string `json:"image"`
	Manifest  string `json:"manifest,omitempty"`
	Metadata  string `json:"metadata"`
	Features  string `json:"features"`
	Overlay   bool   `json:"overlay,omitempty"`
}

func metadataDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return "v1:" + hex.EncodeToString(digest[:])
}

// This fingerprints build inputs without fetching features during container reuse.
// The resolved, ordered lifecycle chain is recorded separately in container metadata.
func composeFeatureSignature(c *config.DevContainerConfig) (string, error) {
	state := struct {
		Features map[string]any
		Order    []string
	}{Features: c.Features, Order: c.OverrideFeatureInstallOrder}
	if len(state.Features) == 0 {
		state.Features = nil
	}
	if len(state.Order) == 0 {
		state.Order = nil
	}
	value, err := json.Marshal(state)
	if err != nil {
		return "", fmt.Errorf("fingerprint compose feature inputs: %w", err)
	}
	return metadataDigest(string(value)), nil
}

func verifiedComposeContract(details *config.ContainerDetails) (*composeContract, error) {
	labels := details.Config.Labels
	value := labels[composeContractLabel]
	if value == "" {
		if labels[overlayStructureLabel] != "" {
			if err := metadata.ValidateImageMetadata(
				labels[metadata.ImageMetadataLabel],
			); err != nil {
				return nil, fmt.Errorf(
					"invalid compose container lifecycle metadata: %w; %s",
					err,
					composeRecreateGuidance,
				)
			}
		}
		return nil, nil
	}
	contract, err := parseComposeContract(value)
	if err != nil {
		return nil, err
	}
	if err := verifyComposeRuntimeMetadata(details, contract); err != nil {
		return nil, err
	}
	return contract, nil
}

func parseComposeContract(value string) (*composeContract, error) {
	var contract composeContract
	if err := json.Unmarshal(
		[]byte(value),
		&contract,
	); err != nil || contract.Version != 1 || contract.Metadata == "" ||
		contract.Features == "" || contract.Workspace == "" || contract.Image == "" {
		return nil, fmt.Errorf(
			"compose container has an invalid or unsupported lifecycle contract; %s",
			composeRecreateGuidance,
		)
	}
	return &contract, nil
}

func verifyCreatedComposeContainer(
	details *config.ContainerDetails,
	expectedContract string,
) error {
	if details == nil || expectedContract == "" ||
		details.Config.Labels[composeContractLabel] != expectedContract {
		return fmt.Errorf(
			"created compose container lifecycle contract does not match the creation plan; rerun workspace up with --recreate",
		)
	}
	_, err := verifiedComposeContract(details)
	return err
}

func (r *runner) selectComposeContainer(
	containers []config.ContainerDetails,
	params *composeContainerParams,
) (*config.ContainerDetails, error) {
	if err := r.verifyComposeUpMembers(containers, params.runParams.options); err != nil {
		return nil, err
	}
	service := params.runParams.parsedConfig.Config.Service
	var selected *config.ContainerDetails
	for i := range containers {
		details := &containers[i]
		if details.State.Status != config.ContainerStatusRemoving &&
			details.Config.Labels[pkgconfig.ComposeServiceLabel] == service {
			selected = details
			break
		}
	}
	return selected, nil
}

func (r *runner) verifyComposeUpMembers(
	containers []config.ContainerDetails,
	options UpOptions,
) error {
	for i := range containers {
		details := &containers[i]
		if details.State.Status == config.ContainerStatusRemoving {
			continue
		}
		if err := r.verifyExistingComposeOwner(details.Config.Labels, options); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) verifyExistingComposeOwner(labels map[string]string, options UpOptions) error {
	value, present := labels[composeContractLabel]
	if !present {
		return nil
	}
	var owner struct {
		Workspace string `json:"workspace"`
	}
	if err := json.Unmarshal([]byte(value), &owner); err != nil || owner.Workspace == "" {
		if !options.Recreate || !r.matchesComposeRecoveryLabels(labels) {
			return fmt.Errorf(
				"cannot verify compose container ownership; %s",
				composeProjectNameGuidance,
			)
		}
		return nil
	}
	return r.verifyComposeOwner(labels, owner.Workspace)
}

func (r *runner) matchesComposeRecoveryLabels(labels map[string]string) bool {
	if len(r.idLabels) == 0 {
		return labels[pkgconfig.DevcontainerIDLabel] == r.id
	}
	return r.matchesComposeIDLabels(labels)
}

func (r *runner) verifyComposeIdentity(
	labels map[string]string,
	project, service, workspace string,
) error {
	if labels[pkgconfig.ComposeProjectLabel] != project ||
		labels[pkgconfig.ComposeServiceLabel] != service {
		return fmt.Errorf(
			"compose container identity does not match the requested project and service; %s",
			composeProjectNameGuidance,
		)
	}
	return r.verifyComposeOwner(labels, workspace)
}

func (r *runner) verifyComposeOwner(labels map[string]string, workspace string) error {
	if workspace != r.id || !r.matchesComposeIDLabels(labels) {
		return fmt.Errorf(
			"compose container belongs to a different workspace; %s",
			composeProjectNameGuidance,
		)
	}
	return nil
}

func (r *runner) matchesComposeIDLabels(labels map[string]string) bool {
	for _, label := range r.idLabels {
		key, value, _ := strings.Cut(label, "=")
		if actual, ok := labels[key]; !ok || actual != value {
			return false
		}
	}
	return true
}

func (r *runner) checkComposeFeatureRecreation(
	details *config.ContainerDetails,
	parsed *config.SubstitutedConfig,
	options UpOptions,
) error {
	if options.NoBuild || options.Recreate || len(parsed.Config.DockerComposeFile) == 0 {
		return nil
	}
	previous, err := r.previousComposeFeatureSignature(details)
	if err != nil || previous == "" {
		return err
	}
	current, err := composeFeatureSignature(parsed.Config)
	if err != nil {
		return err
	}
	if previous != current {
		return fmt.Errorf(
			"compose feature configuration changed; rerun workspace up with --recreate to install the requested features",
		)
	}
	return nil
}

func (r *runner) previousComposeFeatureSignature(details *config.ContainerDetails) (string, error) {
	contract, err := verifiedComposeContract(details)
	if err != nil {
		return "", err
	}
	if contract != nil {
		return contract.Features, nil
	}
	// A legacy result can establish input drift, but never supplies executable hooks.
	last := r.workspaceConfig.LastDevContainerConfig
	if last == nil || last.Config == nil {
		return "", nil
	}
	return composeFeatureSignature(last.Config)
}

func verifyComposeRuntimeMetadata(
	details *config.ContainerDetails,
	contract *composeContract,
) error {
	if err := verifyComposeImageIdentity(details, contract); err != nil {
		return err
	}
	labels := details.Config.Labels
	metadataValue := labels[metadata.ImageMetadataLabel]
	if metadataValue == "" || metadataDigest(metadataValue) != contract.Metadata {
		return fmt.Errorf(
			"compose container lifecycle metadata is incomplete or changed; preserve workspace data and %s",
			composeRecreateGuidance,
		)
	}
	if err := metadata.ValidateImageMetadata(metadataValue); err != nil {
		return fmt.Errorf(
			"invalid compose container lifecycle metadata: %w; %s",
			err,
			composeRecreateGuidance,
		)
	}
	return nil
}

func verifyComposeImageIdentity(details *config.ContainerDetails, contract *composeContract) error {
	if details.ImageID == "" || strings.TrimPrefix(details.ImageID, "sha256:") !=
		strings.TrimPrefix(contract.Image, "sha256:") {
		return fmt.Errorf(
			"compose container image does not match its lifecycle contract; preserve workspace data and %s",
			composeRecreateGuidance,
		)
	}
	if contract.Manifest != "" && (details.ImageManifestDescriptor == nil ||
		string(details.ImageManifestDescriptor.Digest) != contract.Manifest) {
		return fmt.Errorf(
			"compose container image manifest does not match its lifecycle contract; preserve workspace data and %s",
			composeRecreateGuidance,
		)
	}
	return nil
}
