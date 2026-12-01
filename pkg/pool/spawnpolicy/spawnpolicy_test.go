package spawnpolicy

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fieldArg0       = "runArgs[0]"
	fieldMount0     = "mounts[0]"
	fieldSecOpt0    = "securityOpt[0]"
	fieldCapAdd0    = "capAdd[0]"
	fieldFeature0   = "features[0]"
	fieldWorkspace  = "workspaceMount"
	fieldPrivileged = "privileged"
	argPrivileged   = "--privileged"
	argSecurityOpt  = "--security-opt"
	argShmSize      = "--shm-size"
	argInit         = "--init"
	argMount        = "--mount"
	argHostNet      = "--network=host"
	optNoNewPriv    = "no-new-privileges"
	sockPath        = "/var/run/docker.sock"
	linkPath        = "/home/u/link"
	typeBind        = "bind"
	typeVolume      = "volume"
)

type checkCase struct {
	name   string
	s      Settings
	reason Reason // empty means the settings are allowed
	field  string
}

func TestMain(m *testing.M) {
	const home = "/Users/testuser-home"
	hostOS = linux
	for key, value := range map[string]string{
		"HOME":        home,
		"USERPROFILE": home,
		xdgEnv:        "/run/user/4242",
		tmpDirEnv:     "",
	} {
		if err := os.Setenv(key, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

func runCases(t *testing.T, cases []checkCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := Check(tc.s)
			if tc.reason == "" {
				require.NoError(t, err)
				return
			}
			var ref *Refusal
			require.ErrorAs(t, err, &ref)
			assert.Equal(t, tc.reason, ref.Reason)
			assert.Equal(t, tc.field, ref.Field)
		})
	}
}

var fieldCases = []checkCase{
	{
		name:   "security-opt with inner space",
		s:      Settings{SecurityOpt: []string{"no-new-privil eges"}},
		reason: ReasonSecurityOpt,
		field:  fieldSecOpt0,
	},
	{
		name: "security-opt padded no-new-privileges",
		s:    Settings{SecurityOpt: []string{" No-New-Privileges "}},
	},
	{name: "empty settings", s: Settings{}},
	{
		name:   "privileged setting",
		s:      Settings{Privileged: true},
		reason: ReasonPrivileged,
		field:  fieldPrivileged,
	},
	{
		name:   "capAdd NET_ADMIN",
		s:      Settings{CapAdd: []string{"NET_ADMIN"}},
		reason: ReasonCapAdd,
		field:  fieldCapAdd0,
	},
	{
		name:   "capAdd ALL",
		s:      Settings{CapAdd: []string{"ALL"}},
		reason: ReasonCapAdd,
		field:  fieldCapAdd0,
	},
	{
		name:   "capAdd lower case",
		s:      Settings{CapAdd: []string{"x", "sys_admin"}},
		reason: ReasonCapAdd,
		field:  fieldCapAdd0,
	},
	{
		name:   "capAdd harmless name",
		s:      Settings{CapAdd: []string{"CHOWN"}},
		reason: ReasonCapAdd,
		field:  fieldCapAdd0,
	},
	{
		name: "seccomp unconfined", s: Settings{SecurityOpt: []string{"seccomp=unconfined"}},
		reason: ReasonSecurityOpt, field: fieldSecOpt0,
	},
	{
		name: "seccomp colon form", s: Settings{SecurityOpt: []string{"seccomp:unconfined"}},
		reason: ReasonSecurityOpt, field: fieldSecOpt0,
	},
	{
		name:   "apparmor unconfined",
		s:      Settings{SecurityOpt: []string{optNoNewPriv, "apparmor=unconfined"}},
		reason: ReasonSecurityOpt,
		field:  "securityOpt[1]",
	},
	{
		name: "spaced and cased", s: Settings{SecurityOpt: []string{" AppArmor = Unconfined "}},
		reason: ReasonSecurityOpt, field: fieldSecOpt0,
	},
	{
		name: "selinux disabled", s: Settings{SecurityOpt: []string{"label=disable"}},
		reason: ReasonSecurityOpt, field: fieldSecOpt0,
	},
	{
		name:   "custom seccomp profile",
		s:      Settings{SecurityOpt: []string{"seccomp=/tmp/open.json"}},
		reason: ReasonSecurityOpt,
		field:  fieldSecOpt0,
	},
	{
		name: "systempaths", s: Settings{SecurityOpt: []string{"systempaths=unconfined"}},
		reason: ReasonSecurityOpt, field: fieldSecOpt0,
	},
	{
		name:   "no-new-privileges off",
		s:      Settings{SecurityOpt: []string{"no-new-privileges=false"}},
		reason: ReasonSecurityOpt,
		field:  fieldSecOpt0,
	},
	{name: optNoNewPriv, s: Settings{SecurityOpt: []string{optNoNewPriv}}},
	{
		name: "no-new-privileges true",
		s: Settings{
			SecurityOpt: []string{" No-New-Privileges:true ", "no-new-privileges=true"},
		},
	},
}

func TestCheckFields(t *testing.T) {
	t.Parallel()
	runCases(t, fieldCases)
}

func TestCheckFeatures(t *testing.T) {
	t.Parallel()
	const prefix = "ghcr.io/devcontainers/features/"
	runCases(t, []checkCase{
		{name: "node feature", s: Settings{Features: []string{prefix + "node:1"}}},
		{
			name:   "docker-in-docker",
			s:      Settings{Features: []string{prefix + "docker-in-docker:2"}},
			reason: ReasonDockerInDocker,
			field:  fieldFeature0,
		},
		{
			name: "docker-outside-of-docker",
			s: Settings{
				Features: []string{prefix + "node:1", prefix + "docker-outside-of-docker:1"},
			},
			reason: ReasonDockerInDocker,
			field:  "features[1]",
		},
		{
			name:   "legacy docker-from-docker",
			s:      Settings{Features: []string{prefix + "docker-from-docker:1"}},
			reason: ReasonDockerInDocker,
			field:  fieldFeature0,
		},
		{
			name:   "upper case",
			s:      Settings{Features: []string{"GHCR.IO/Acme/Docker-In-Docker@sha256:abc"}},
			reason: ReasonDockerInDocker,
			field:  fieldFeature0,
		},
		{
			name: "local dind feature", s: Settings{Features: []string{"./features/dind"}},
			reason: ReasonDockerInDocker, field: fieldFeature0,
		},
		{
			name:   "tarball url",
			s:      Settings{Features: []string{"https://example.test/docker-in-docker.tgz"}},
			reason: ReasonDockerInDocker,
			field:  fieldFeature0,
		},
	})
}

func TestCheckReportsFirstRefusalInFixedOrder(t *testing.T) {
	t.Parallel()
	err := Check(Settings{Privileged: true, CapAdd: []string{"ALL"}, RunArgs: []string{argHostNet}})
	var ref *Refusal
	require.ErrorAs(t, err, &ref)
	assert.Equal(t, ReasonPrivileged, ref.Reason)
}

func TestRefusalNeverEchoesValues(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t-token-value"
	s := Settings{
		RunArgs: []string{
			"--env=API_KEY=" + secret,
			"--label",
			secret,
			"-v",
			secret + ":/x",
			"--security-opt=" + secret,
		},
		CapAdd:      []string{secret},
		SecurityOpt: []string{secret},
		Mounts: []Mount{
			{Type: typeBind, Source: sockPath, Target: secret, Other: []string{secret}},
		},
		WorkspaceMount: "type=bind,source=" + secret + ",target=/w," + secret + "=1",
		Features:       []string{"docker-in-docker-" + secret},
	}
	c := collector{}
	c.fields(s)
	c.mounts(s)
	c.runArgs(s.RunArgs)
	require.NotEmpty(t, c.found)
	for _, r := range c.found {
		assert.NotContains(t, r.Error(), secret)
	}
	err := Check(s)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
	assert.False(t, errors.Is(err, errors.New("x")))
	err = Check(Settings{Features: s.Features})
	var ref *Refusal
	require.ErrorAs(t, err, &ref)
	assert.Equal(t, ReasonDockerInDocker, ref.Reason)
	assert.NotContains(t, err.Error(), secret)
}
