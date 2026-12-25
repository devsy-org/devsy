package poolconfig

import (
	"regexp"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
)

func (s *PoolConfigSuite) TestWorkspaceLimitResolution() {
	cases := []struct {
		name string
		yaml string
		want ResourceLimits
	}{
		{"defaults", "", ResourceLimits{4 << 30, 1024, 2_000_000_000}},
		{"partial", "cpus: 0.01", ResourceLimits{4 << 30, 1024, 10_000_000}},
		{"memory floor", "memory: 6m", ResourceLimits{6 << 20, 1024, 2_000_000_000}},
		{
			"caps",
			"memory: 16g, pids: 4096, cpus: 16",
			ResourceLimits{16 << 30, 4096, 16_000_000_000},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			p := s.parseMinimal(workspaceLimitYAML(tc.yaml))
			l, err := LimitsFrom(p.Spec.Workspace.Limits)
			s.Require().NoError(err)
			s.Equal(tc.want, l)
			s.True(l.Valid())
			s.NoError(spawnpolicy.Check(spawnpolicy.Settings{RunArgs: []string{
				"--memory", strconv.FormatInt(l.MemoryBytes, 10),
				"--pids-limit", strconv.FormatInt(l.Pids, 10),
				"--cpus", l.CPUString(),
			}}))
		})
	}

	l, err := LimitsFrom(s.loadExample().Spec.Workspace.Limits)
	s.Require().NoError(err)
	s.Equal(ResourceLimits{6 << 30, 1536, 2_500_000_000}, l)
}

func (s *PoolConfigSuite) TestWorkspaceLimitRejections() {
	const nullValue, canary = "null", "paste-secret-here"
	cases := map[string][]string{
		"memory": {`"0"`, "-3g", "17g", "6291455b", "4099", "[invalid-memory]", canary, nullValue},
		"pids":   {"0", "-33", "4097", `"1536"`, "true", canary, nullValue},
		"cpus": {
			"0",
			"-1.25",
			"16.25",
			`"1.25"`,
			"0.009999999",
			"0.0000000001",
			canary,
			nullValue,
		},
	}
	for _, field := range sortedKeys(cases) {
		for _, value := range cases[field] {
			s.Run(field+"/"+value, func() {
				data := append(s.readMinimal(), workspaceLimitYAML(field+": "+value)...)
				_, err := Parse(data)
				var limitErr InvalidWorkspaceLimitError
				s.Require().ErrorAs(err, &limitErr)
				path := workspaceLimitPrefix + field
				s.Equal(path, limitErr.Field)
				s.Regexp(`^(parse pool config: )?`+regexp.QuoteMeta(path)+
					` \(line [0-9]+\): invalid workspace limit$`, err.Error())
			})
		}
	}
}

func (s *PoolConfigSuite) TestWorkspaceLimitsUseStrictSchema() {
	_, err := Parse(append(s.readMinimal(), workspaceLimitYAML("CPUs: 2")...))
	s.Require().ErrorContains(err, "spec.workspace.limits")
	s.ErrorContains(err, "unknown field")
}

func (s *PoolConfigSuite) TestWorkspaceLimitsVersionsUseEffectiveValues() {
	const defaultHash = "sha256:41b3a7e96065410019f649402eb85ba29a5e62b08c63a6d836725ef76e4d09e6"
	const pinMessage = "Update this pin only for an intentional policy-version change. " +
		"Audit records and `pool validate` carry this version."
	defaultPolicy, defaultConfig := s.versions(s.parseMinimal(""))
	s.Equal(defaultHash, defaultPolicy, pinMessage)
	for _, fields := range []string{"memory: 4g", "memory: 4096m", "memory: 4g, pids: 1024, cpus: 2"} {
		s.Run(fields, func() {
			policy, config := s.versions(s.parseMinimal(workspaceLimitYAML(fields)))
			s.Equal(defaultHash, policy, pinMessage)
			s.Equal(defaultConfig, config)
		})
	}

	policy, config := s.versions(s.parseMinimal(workspaceLimitYAML("memory: 1g, cpus: 1.5")))
	otherPolicy, otherConfig := s.versions(
		s.parseMinimal(workspaceLimitYAML("memory: 1024m, cpus: 1.50")),
	)
	s.Equal(policy, otherPolicy)
	s.Equal(config, otherConfig)
	s.NotEqual(defaultPolicy, policy)
	s.NotEqual(defaultConfig, config)
}

func workspaceLimitYAML(fields string) string {
	return "  workspace:\n    limits: {" + fields + "}\n"
}
