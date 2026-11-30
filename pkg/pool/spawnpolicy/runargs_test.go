package spawnpolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func args(a ...string) Settings { return Settings{RunArgs: a} }

type argCase struct {
	name   string
	args   []string
	reason Reason
	field  string
}

func refusedCoreCases() []argCase {
	return []argCase{
		{"privileged flag", []string{argPrivileged}, ReasonPrivileged, fieldArg0},
		{"privileged true", []string{"--privileged=true"}, ReasonPrivileged, fieldArg0},
		{"privileged TRUE", []string{"--privileged=TRUE"}, ReasonPrivileged, fieldArg0},
		{"privileged false", []string{"--privileged=false"}, ReasonPrivileged, fieldArg0},
		{"privileged upper", []string{"--PRIVILEGED"}, ReasonPrivileged, fieldArg0},
		{"privileged leading space", []string{" --privileged"}, ReasonPrivileged, fieldArg0},
		{"privileged trailing space", []string{"--privileged "}, ReasonPrivileged, fieldArg0},
		{"privileged tab", []string{"--privileged\t"}, ReasonPrivileged, fieldArg0},
		{
			"privileged after allowed",
			[]string{argInit, argPrivileged},
			ReasonPrivileged,
			"runArgs[1]",
		},
		{"privileged glued to another", []string{"--rm --privileged"}, ReasonRunArg, fieldArg0},
		{"cap-add equals", []string{"--cap-add=ALL"}, ReasonCapAdd, fieldArg0},
		{"cap-add split", []string{"--cap-add", "NET_ADMIN"}, ReasonCapAdd, fieldArg0},
		{
			"cap-add one element with space",
			[]string{"--cap-add NET_ADMIN"},
			ReasonCapAdd,
			fieldArg0,
		},
		{"cap-add upper", []string{"--CAP-ADD=all"}, ReasonCapAdd, fieldArg0},
		{"cap-drop", []string{"--cap-drop=ALL"}, ReasonCapAdd, fieldArg0},
		{"network host", []string{argHostNet}, ReasonNetwork, fieldArg0},
		{"network split", []string{"--network", "host"}, ReasonNetwork, fieldArg0},
		{"network bridge", []string{"--network=bridge"}, ReasonNetwork, fieldArg0},
		{"network none", []string{"--network=none"}, ReasonNetwork, fieldArg0},
		{"net alias", []string{"--net=host"}, ReasonNetwork, fieldArg0},
		{"net alias split", []string{"--net", "container:x"}, ReasonNetwork, fieldArg0},
		{"link", []string{"--link=db"}, ReasonNetwork, fieldArg0},
	}
}

func refusedNamespaceCases() []argCase {
	return []argCase{
		{"dns flag", []string{"--dns=8.8.8.8"}, ReasonDNS, fieldArg0},
		{"dns-search", []string{"--dns-search=x"}, ReasonDNS, fieldArg0},
		{"add-host", []string{"--add-host=api:10.0.0.1"}, ReasonDNS, fieldArg0},
		{"pid host", []string{"--pid=host"}, ReasonPID, fieldArg0},
		{"pid split", []string{"--pid", "host"}, ReasonPID, fieldArg0},
		{"ipc host", []string{"--ipc=host"}, ReasonIPC, fieldArg0},
		{"ipc shareable", []string{"--ipc", "shareable"}, ReasonIPC, fieldArg0},
		{"userns flag", []string{"--userns=host"}, ReasonUserNS, fieldArg0},
		{"device flag", []string{"--device=/dev/kmsg"}, ReasonDevice, fieldArg0},
		{"device split", []string{"--device", "/dev/sda"}, ReasonDevice, fieldArg0},
		{"device cgroup rule", []string{"--device-cgroup-rule=c *:* rwm"}, ReasonDevice, fieldArg0},
		{"gpus", []string{"--gpus=all"}, ReasonDevice, fieldArg0},
		{
			"security-opt seccomp",
			[]string{"--security-opt=seccomp=unconfined"},
			ReasonSecurityOpt,
			fieldArg0,
		},
		{
			"security-opt split",
			[]string{argSecurityOpt, "apparmor=unconfined"},
			ReasonSecurityOpt,
			fieldArg0,
		},
		{
			"security-opt label",
			[]string{"--security-opt=label=disable"},
			ReasonSecurityOpt,
			fieldArg0,
		},
		{"security-opt missing value", []string{argSecurityOpt}, ReasonSecurityOpt, fieldArg0},
		{
			"security-opt flag as value",
			[]string{argSecurityOpt, argPrivileged},
			ReasonSecurityOpt,
			fieldArg0,
		},
		{"publish flag", []string{"--publish=8080:80"}, ReasonPublish, fieldArg0},
		{"publish short split", []string{"-p", "8080:80"}, ReasonPublish, fieldArg0},
		{"publish short attached", []string{"-p8080:80"}, ReasonPublish, fieldArg0},
		{"publish all", []string{"-P"}, ReasonPublish, fieldArg0},
		{"publish-all long", []string{"--publish-all"}, ReasonPublish, fieldArg0},
		{"volumes-from", []string{"--volumes-from=other"}, ReasonMount, fieldArg0},
		{"volume upper", []string{"--VOLUME=/var/run/docker.sock:/x"}, ReasonMount, fieldArg0},
		{
			"mount spaced",
			[]string{" --mount=type=bind,source=/var/run/docker.sock,target=/x"},
			ReasonMount,
			fieldArg0,
		},
	}
}

func TestRunArgsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range append(refusedCoreCases(), refusedNamespaceCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ref *Refusal
			require.ErrorAs(t, Check(args(tc.args...)), &ref)
			assert.Equal(t, tc.reason, ref.Reason)
			assert.Equal(t, tc.field, ref.Field)
		})
	}
}

func TestRunArgsDefaultDeny(t *testing.T) {
	t.Parallel()
	unknown := [][]string{
		{"--runtime=nvidia"},
		{"--sysctl=net.ipv4.ip_forward=1"},
		{"--uts=host"},
		{"--cgroupns=host"},
		{"--ulimit", "nofile=1024:2048"},
		{"--cpu-shares=262144"},
		{"--cpuset-cpus=0"},
		{"--stop-timeout=99999999"},
		{"--ulimit=memlock=-1"},
		{"--cgroup-parent=/x"},
		{"--label=devsy.sh/pool=other"},
		{"-l", "a=b"},
		{"--name=x"},
		{"--env=HTTPS_PROXY=x"},
		{"-e", "HTTPS_PROXY=x"},
		{"--env-file=/etc/shadow"},
		{"--entrypoint=sh"},
		{"--log-driver=syslog"},
		{"--tmpfs=/x"},
		{"--pull=never"},
		{"--ip=10.0.0.5"},
		{"--mac-address=00:00:00:00:00:00"},
		{"--oom-score-adj=-1000"},
		{"--storage-opt=size=1g"},
		{"--isolation=process"},
		{"--cidfile=/tmp/x"},
		{"--rm"},
		{"-d"},
		{"-it"},
		{"-dv/var/run/docker.sock:/x"},
		{"-itv", "/var/run/docker.sock:/x"},
		{"alpine"},
		{"alpine", "sh"},
		{"--"},
		{"-"},
		{""},
		{"--="},
		{"--=x"},
		{"-=x"},
		{"-x"},
		{argInit, "extra"},
		{argShmSize},
		{"--memory"},
		{"--init=true", argPrivileged},
		{argShmSize, argPrivileged},
		{"--memory", "-x"},
		{"\u00a0--privileged"},
		{"--privileged\u00a0"},
		{"--net\u200bwork=host"},
		{"\uff0d\uff0dnetwork=host"},
		{"--Shm-Size=1g"},
		{" --init"},
		{"--init "},
	}
	for _, a := range unknown {
		t.Run(joinName(a), func(t *testing.T) {
			t.Parallel()
			require.Error(t, Check(args(a...)))
		})
	}
}

func TestRunArgsAllowed(t *testing.T) {
	t.Parallel()
	allowed := [][]string{
		nil,
		{argInit},
		{"--read-only"},
		{"--read-only=true"},
		{"--shm-size=1g"},
		{argShmSize, "1g"},
		{"--memory=2g", "--cpus=2"},
		{"-m", "2g"},
		{"-m2g"},
		{"-m=2g"},
		{"--pids-limit", "512"},
		{"--memory-swap", "4g"},
		{"--user=1000:1000"},
		{"-u", "1000"},
		{"-w", "/work"},
		{"--hostname=agent"},
		{"--platform=linux/amd64"},
		{"--security-opt=no-new-privileges"},
		{argSecurityOpt, optNoNewPriv},
		{"-v", "cache:/cache"},
		{"-v", "/home/u/proj:/work:ro"},
		{"--volume=cache:/cache"},
		{"-v", "/cache"},
		{argMount, "type=volume,source=cache,target=/cache"},
		{"--mount=type=tmpfs,target=/tmp,tmpfs-size=64m"},
		{"--mount=type=bind,source=/home/u/proj,target=/w,readonly"},
	}
	for _, a := range allowed {
		t.Run(joinName(a), func(t *testing.T) {
			t.Parallel()
			require.NoError(t, Check(args(a...)))
		})
	}
}

func TestRunArgsConsumedValueNeverHidesAFlag(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		{"-v=", argPrivileged},
		{argShmSize, argPrivileged},
		{"-m", argHostNet},
		{"--pids-limit", "--cap-add=ALL"},
		{argMount, argPrivileged},
	}
	for _, a := range cases {
		t.Run(joinName(a), func(t *testing.T) {
			t.Parallel()
			var found []Reason
			c := collector{}
			c.runArgs(a)
			for _, r := range c.found {
				found = append(found, r.Reason)
			}
			assert.Contains(t, found, firstFlagReason(a[1]))
		})
	}
}

func firstFlagReason(tok string) Reason {
	return parseFlag(tok).reason()
}

func joinName(a []string) string {
	if len(a) == 0 {
		return "none"
	}
	name := ""
	for _, s := range a {
		name += "[" + s + "]"
	}
	return name
}
