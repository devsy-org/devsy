package poolconfig

import (
	"encoding/json"
)

const (
	goldenPolicyVersion = "sha256:c72b7d3a459d1545299baafd8c35df42fe6f11ba32a8f50d40405bfe8a893ad1"
	goldenConfigVersion = "sha256:f93aeef81c91781ad82248f1128f19fe881d53644c0b43da983e7f3f73542a5d"

	goldenRawCIDR = "2001:0DB8:0000::/32"
	goldenCIDR    = "2001:db8::/32"
	goldenPlain   = "plain"
	goldenReview  = "review"
	goldenRun     = "run"
	goldenGit     = "tgt-git"
	goldenEnv     = "tgt-env"
	goldenHook    = "tgt-hook"
)

// unnormalizedPool has every list the normalization touches out of order or
// duplicated, mixed-case repository names, a CIDR in a non-canonical form and
// workspace limits spelled out as their defaults.
func unnormalizedPool() *Pool {
	memory, pids, cpus := "4g", int64(1024), json.Number("2.0")
	return &Pool{
		APIVersion: APIVersion,
		Kind:       Kind,
		Metadata:   Metadata{Name: "golden"},
		Spec: Spec{
			Source:   Source{Repo: "https://github.com/acme/app", Ref: "main"},
			Provider: Provider{Name: "docker", Options: map[string]string{"b": "2", "a": "1"}},
			Workspace: Workspace{
				Limits: WorkspaceLimits{Memory: &memory, Pids: &pids, CPUs: &cpus},
			},
			Capacity: Capacity{MaxConcurrent: 2, MaxQueued: 4, Warm: 1},
			Egress: Egress{
				Default: "deny",
				Allow: []AllowRule{
					{Host: "api.example.com", Ports: []int{443, 80, 443, 8443, 80}},
					{CIDR: goldenRawCIDR, Ports: []int{9000, 22, 22}},
					{CIDR: "198.51.100.0/24", Ports: []int{3, 2, 1}},
				},
			},
			Credentials: []Credential{
				{
					Name:    credGitHub,
					Mode:    "mint",
					Deliver: []string{goldenGit, goldenEnv, goldenGit, goldenHook},
					GitHubApp: &GitHubApp{
						AppID:          "1",
						InstallationID: "2",
						PrivateKey:     "key",
						Scope: &MintScope{
							Repositories: []string{
								"Golden/Zeta", "golden/alpha", "GOLDEN/ZETA", "golden/Beta",
							},
							Permissions: map[string]string{"contents": "read"},
						},
					},
				},
				{
					Name:    goldenPlain,
					Mode:    "inject",
					Deliver: []string{"z", "a", "z"},
					Secret:  "SECRET",
				},
			},
			Agents: map[string]Agent{
				goldenReview: {
					Command:     []string{goldenRun, "b", "a"},
					Credentials: []string{goldenPlain, credGitHub, goldenPlain},
				},
				"build": {Command: []string{goldenRun}, Credentials: []string{credGitHub}},
			},
			Audit: Audit{Dir: "/var/audit", RetainDays: 30},
		},
	}
}

func (s *PoolConfigSuite) TestNormalizedVersionsGolden() {
	policy, config := s.versions(unnormalizedPool())
	s.Equal(goldenPolicyVersion, policy)
	s.Equal(goldenConfigVersion, config)
}

// A pool without lists keeps its nil lists, which hash as null and not as an
// empty list.
func (s *PoolConfigSuite) TestNilListsGolden() {
	p := unnormalizedPool()
	p.Spec.Egress.Allow, p.Spec.Credentials, p.Spec.Agents = nil, nil, nil
	policy, config := s.versions(p)
	s.Equal("sha256:57c859e42cd5d426ba8132f04843199eb78485a1142c73ad34316dd1665e6a10", policy)
	s.Equal("sha256:ba52c0f94360dfa234f4c252212f1a0efd55c1689a477bd75d49a143a1751d28", config)
	s.Nil(p.Spec.Agents)
}

// Limits that fail to resolve are hashed as written, not defaulted or cleared.
func (s *PoolConfigSuite) TestInvalidLimitsGolden() {
	p := unnormalizedPool()
	zero := int64(0)
	p.Spec.Workspace.Limits.Pids = &zero
	policy, config := s.versions(p)
	s.Equal("sha256:5bcce3f0ee08101edd72b9dbd601f2c55e34f3fc1a37428f0bb007c6872ce96e", policy)
	s.Equal("sha256:82bf7d7fdd156f25504ccef234615ec25815f6aa172051956ec7fff30d5e0cba", config)
	s.Equal("4g", *p.Spec.Workspace.Limits.Memory)
	s.Equal(int64(0), *p.Spec.Workspace.Limits.Pids)
}

func (s *PoolConfigSuite) TestVersionsLeaveThePoolUntouched() {
	p := unnormalizedPool()
	before, err := json.Marshal(p)
	s.Require().NoError(err)
	s.versions(p)
	after, err := json.Marshal(p)
	s.Require().NoError(err)
	s.JSONEq(string(before), string(after))
	s.Equal([]int{443, 80, 443, 8443, 80}, p.Spec.Egress.Allow[0].Ports)
	s.Equal(goldenRawCIDR, p.Spec.Egress.Allow[1].CIDR)
	s.Equal("4g", *p.Spec.Workspace.Limits.Memory)
}

func (s *PoolConfigSuite) TestNormalizedFormsShareVersions() {
	canonical := unnormalizedPool()
	canonical.Spec.Egress.Allow[0].Ports = []int{80, 443, 8443}
	canonical.Spec.Egress.Allow[1].CIDR = goldenCIDR
	canonical.Spec.Egress.Allow[1].Ports = []int{22, 9000}
	canonical.Spec.Egress.Allow[2].Ports = []int{1, 2, 3}
	canonical.Spec.Credentials[0].Deliver = []string{goldenEnv, goldenGit, goldenHook}
	canonical.Spec.Credentials[0].GitHubApp.Scope.Repositories = []string{
		"golden/alpha", "golden/beta", "golden/zeta",
	}
	canonical.Spec.Credentials[1].Deliver = []string{"a", "z"}
	canonical.Spec.Agents[goldenReview] = Agent{
		Command:     []string{goldenRun, "b", "a"},
		Credentials: []string{credGitHub, goldenPlain},
	}
	policy, config := s.versions(canonical)
	s.Equal(goldenPolicyVersion, policy)
	s.Equal(goldenConfigVersion, config)
}
