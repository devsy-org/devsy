package docker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
)

var testStartOptions = provider.StartOptions{
	Policy: func(context.Context, provider.PolicyVerdict) error { return nil },
}

const probeOK = `{"v":1,"checks":[{"name":"proxy_tcp","result":"reached"},` +
	`{"name":"dns_embedded","result":"reached"},{"name":"direct_tcp_v4","result":"blocked"},` +
	`{"name":"direct_tcp_v6","result":"blocked"},{"name":"metadata_tcp","result":"blocked"},` +
	`{"name":"dns_public_udp","result":"blocked"}]}`

func (d *daemon) RunProbe(
	ctx context.Context,
	id string,
	req StreamRequest,
) (provider.ExecResult, error) {
	_, err := d.Run(ctx, nounContainer, verbStart, "--", id)
	if err != nil {
		return provider.ExecResult{}, err
	}
	if req.MaxStdout != 4096 || req.MaxStderr != 4096 {
		return provider.ExecResult{}, errInjected
	}
	if d.probeRun != nil {
		return d.probeRun(ctx)
	}
	return provider.ExecResult{Stdout: []byte(probeOK)}, nil
}

func (d *daemon) enforcedInspect(o object) container.InspectResponse {
	n, _ := d.find(kindNetwork, o.network)
	in := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:    o.id,
			Name:  "/" + o.name,
			Image: simulatedImageID(o.image),
			State: &container.State{
				Status:  container.ContainerState(simulatedStatus(o)),
				Running: o.began != 0 && !o.exited,
			},
			HostConfig: &container.HostConfig{
				NetworkMode: container.NetworkMode(o.network),
				CapDrop: createValues(
					o.args,
					"--cap-drop",
				),
				SecurityOpt: createValues(o.args, flagSecurityOpt),
				Resources:   simulatedResources(o.args),
			},
		},
		Config: &container.Config{Labels: o.labels, Env: d.simulatedEnv(o)},
		NetworkSettings: &container.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{n.name: {}},
		},
	}
	if o.resourceKind() == kindWorkspace && d.probeInspect != nil {
		d.probeInspect(&in)
	}
	return in
}

func simulatedResources(args []string) container.Resources {
	memory, _ := strconv.ParseInt(lastCreateValue(args, flagMemory), 10, 64)
	swap, _ := strconv.ParseInt(lastCreateValue(args, flagMemorySwap), 10, 64)
	pids, _ := strconv.ParseInt(lastCreateValue(args, flagPidsLimit), 10, 64)
	return container.Resources{
		Memory: memory, MemorySwap: swap, PidsLimit: &pids,
		NanoCPUs: spawnpolicy.ParseNanoCPUs(lastCreateValue(args, flagCPUs)),
	}
}

func lastCreateValue(args []string, flag string) string {
	values := createValues(args, flag)
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

func simulatedImageID(ref string) string {
	if validImageID(ref) {
		return ref
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(ref)))
}

func (d *daemon) simulatedEnv(o object) []string {
	env := createValues(o.args, flagEnv)
	if o.resourceKind() != kindWorkspace {
		return env
	}
	overridden := make(map[string]bool, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		overridden[key] = true
	}
	for _, entry := range d.workspaceImageEnv {
		key, _, _ := strings.Cut(entry, "=")
		if !overridden[key] {
			env = append(env, entry)
		}
	}
	return env
}

func createValues(args []string, flag string) []string {
	var values []string
	args = args[:max(slices.Index(args, "--"), 0)]
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			values = append(values, args[i+1])
		}
	}
	return values
}

type failingWorkspaceStart struct {
	*daemon
	session string
}

func (d failingWorkspaceStart) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 4 && args[0] == nounContainer && args[1] == verbStart {
		if ws, ok := d.named(
			kindWorkspace,
			resourcePrefix+d.session+"-workspace",
		); ok &&
			ws.id == args[3] {
			return nil, errInjected
		}
	}
	return d.daemon.Run(ctx, args...)
}
