package workspace

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/dependencies"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/devsy-org/devsy/providers"
	"github.com/stretchr/testify/suite"
)

const dependencyContractSecret = "private-provenance-never-reported"

type providerDependencyContractSuite struct {
	suite.Suite
	catalog *dependencies.Catalog
}

func TestProviderDependencyContract(t *testing.T) {
	suite.Run(t, new(providerDependencyContractSuite))
}

func (s *providerDependencyContractSuite) SetupTest() {
	catalog, err := dependencies.LoadCatalog()
	s.Require().NoError(err)
	s.catalog = catalog
}

func (s *providerDependencyContractSuite) TestBuiltInsMatchTheirCatalogBinding() {
	for source, execution := range map[string]string{
		DefaultDockerCommand:         "internal_docker",
		providerDependencyPodman:     "internal_podman",
		providerDependencyApple:      "internal_apple",
		providerDependencyKubernetes: "internal_kubernetes",
	} {
		manifest := s.manifest(source)
		manifest.Name = "renamed-" + source

		contract, err := providerDependencyContract(s.catalog, manifest)

		s.Require().NoError(err, source)
		s.Equal(dependencies.SourceInternal, contract.Source.Kind, source)
		s.Equal(source, contract.Source.InternalID, source)
		s.Equal(execution, contract.ExecutionContract, source)
		match, err := s.catalog.Match(contract)
		s.Require().NoError(err, source)
		s.True(match.ContractVerified, source)
		s.Len(match.Requirements, 1, source)
	}
}

func (s *providerDependencyContractSuite) TestAnEditedBuiltInIsUnverified() {
	for name, edit := range map[string]func(*provider.ProviderConfig){
		"description": func(m *provider.ProviderConfig) { m.Description = "changed" },
		"default command": func(m *provider.ProviderConfig) {
			m.Options[dependencyContractOption].Default = "/tmp/other"
		},
		"option command": func(m *provider.ProviderConfig) {
			m.Options[dependencyContractOption].Command = "echo " + dependencyContractSecret
		},
		"sub options command": func(m *provider.ProviderConfig) {
			m.Options[dependencyContractOption].SubOptionsCommand = "echo child"
		},
		"agent path": func(m *provider.ProviderConfig) { m.Agent.Docker.Path = "/bin/sh" },
		"not local":  func(m *provider.ProviderConfig) { m.Agent.Local = dependencyContractFalse },
		"missing option": func(m *provider.ProviderConfig) {
			delete(m.Options, dependencyContractOption)
		},
	} {
		manifest := s.manifest(DefaultDockerCommand)
		edit(&manifest)

		contract, err := providerDependencyContract(s.catalog, manifest)

		s.Require().NoError(err, name)
		s.assertUnsupported(contract, name)
	}
}

func (s *providerDependencyContractSuite) TestOnlyAnInternalSourceCanBeBuiltIn() {
	for name, source := range map[string]provider.ProviderSource{
		"github":                {Internal: true, Raw: DefaultDockerCommand, Github: dependencyContractSecret},
		"file":                  {Internal: true, Raw: DefaultDockerCommand, File: dependencyContractSecret},
		"url":                   {Internal: true, Raw: DefaultDockerCommand, URL: dependencyContractSecret},
		"external":              {Raw: DefaultDockerCommand, Github: dependencyContractSecret},
		"unknown":               {Internal: true, Raw: dependencyContractSecret},
		"no name":               {Internal: true},
		"internal flag cleared": {Raw: DefaultDockerCommand},
	} {
		manifest := s.manifest(DefaultDockerCommand)
		manifest.Source = source

		contract, err := providerDependencyContract(s.catalog, manifest)

		s.Require().NoError(err, name)
		s.assertUnsupported(contract, name)
	}
}

func (s *providerDependencyContractSuite) TestAnInstalledIconRevisionStaysVerified() {
	manifest := s.manifest(DefaultDockerCommand)
	manifest.IconRevision = "installed-revision"

	contract, err := providerDependencyContract(s.catalog, manifest)

	s.Require().NoError(err)
	s.Equal(dependencies.SourceInternal, contract.Source.Kind)
	s.Equal("internal_docker", contract.ExecutionContract)
}

func (s *providerDependencyContractSuite) TestADisplayNameCannotImpersonateABuiltIn() {
	manifest := s.manifest(DefaultDockerCommand)
	manifest.Name = DefaultDockerCommand
	manifest.Source = provider.ProviderSource{Github: "someone/" + DefaultDockerCommand}

	contract, err := providerDependencyContract(s.catalog, manifest)

	s.Require().NoError(err)
	s.assertUnsupported(contract, "impersonation")
}

func (s *providerDependencyContractSuite) TestTheBindingChecksTheEmbeddedDefinitionItself() {
	for _, source := range []string{
		DefaultDockerCommand, providerDependencyPodman, providerDependencyApple, providerDependencyKubernetes,
	} {
		binding, ok := providerDependencyBuiltIn(source)
		s.Require().True(ok, source)
		manifest := s.manifest(source)
		s.True(binding.matchesManifest(manifest), source)

		notLocal := manifest
		notLocal.Agent.Local = dependencyContractFalse
		s.False(binding.matchesManifest(notLocal), source)

		option := *manifest.Options[binding.option]
		s.True(binding.matchesOption(&option), source)
		s.False(binding.matchesOption(nil), source)
		for name, edit := range map[string]func(*types.Option){
			"default value": func(o *types.Option) { o.Default = "/tmp/other" },
			"command":       func(o *types.Option) { o.Command = "echo x" },
			"sub options":   func(o *types.Option) { o.SubOptionsCommand = "echo x" },
		} {
			edited := option
			edit(&edited)
			s.False(binding.matchesOption(&edited), source+" "+name)
		}
	}
}

func (s *providerDependencyContractSuite) TestAPodmanDefinitionIsNotADockerBinding() {
	docker, _ := providerDependencyBuiltIn(DefaultDockerCommand)
	podman, _ := providerDependencyBuiltIn(providerDependencyPodman)
	dockerAgent := s.manifest(DefaultDockerCommand).Agent
	podmanAgent := s.manifest(providerDependencyPodman).Agent

	s.True(docker.matchesAgent(dockerAgent))
	s.True(podman.matchesAgent(podmanAgent))
	s.False(docker.matchesAgent(podmanAgent))
	s.False(podman.matchesAgent(dockerAgent))
	s.False(providerDependencyBinding{tool: "other"}.matchesAgent(dockerAgent))

	dockerWithPodmanRuntime := dockerAgent
	dockerWithPodmanRuntime.Docker.Runtime = providerDependencyPodman
	podmanWithoutRuntime := podmanAgent
	podmanWithoutRuntime.Docker.Runtime = ""
	s.False(docker.matchesAgent(dockerWithPodmanRuntime))
	s.False(podman.matchesAgent(podmanWithoutRuntime))
}

func (s *providerDependencyContractSuite) TestACatalogMatchMustAgreeWithTheBinding() {
	binding, _ := providerDependencyBuiltIn(DefaultDockerCommand)
	match, err := s.catalog.Match(dependencies.ProviderContract{
		Source: dependencies.ProviderSource{
			Kind: dependencies.SourceInternal, InternalID: DefaultDockerCommand,
		},
		ExecutionContract: binding.execution,
	})
	s.Require().NoError(err)
	s.True(binding.matchesCatalog(match))

	for name, edit := range map[string]func(*dependencies.ContractMatch){
		"unverified": func(m *dependencies.ContractMatch) { m.ContractVerified = false },
		"no requirements": func(m *dependencies.ContractMatch) {
			m.Requirements = nil
		},
		"tool":  func(m *dependencies.ContractMatch) { m.Requirements[0].ToolID = "other" },
		"scope": func(m *dependencies.ContractMatch) { m.Requirements[0].Scope = "guest" },
		"option": func(m *dependencies.ContractMatch) {
			m.Requirements[0].ExecutableOption = "OTHER_PATH"
		},
		"configuration": func(m *dependencies.ContractMatch) {
			m.Requirements[0].ConfigurationOption = "KUBERNETES_CONFIG"
		},
	} {
		edited := match
		edited.Requirements = append([]dependencies.Requirement(nil), match.Requirements...)
		edit(&edited)
		s.False(binding.matchesCatalog(edited), name)
	}
}

func (s *providerDependencyContractSuite) assertUnsupported(
	contract dependencies.ProviderContract,
	name string,
) {
	s.T().Helper()
	s.Equal(dependencies.SourceFile, contract.Source.Kind, name)
	s.Equal("unreviewed-provider", contract.Source.Location, name)
	s.Empty(contract.Source.InternalID, name)
	s.Empty(contract.ExecutionContract, name)
	s.NotContains(
		contract.Source.Location+contract.Source.Repository,
		dependencyContractSecret,
		name,
	)
	match, err := s.catalog.Match(contract)
	s.Require().NoError(err, name)
	s.False(match.ContractVerified, name)
	s.Empty(match.Requirements, name)
}

const (
	dependencyContractOption = "DOCKER_PATH"
	dependencyContractFalse  = "false"
)

func (s *providerDependencyContractSuite) manifest(source string) provider.ProviderConfig {
	parsed, err := provider.ParseProvider(
		strings.NewReader(providers.GetBuiltInProviders()[source]),
	)
	s.Require().NoError(err)
	parsed.Source = provider.ProviderSource{Internal: true, Raw: source}
	return *parsed
}
