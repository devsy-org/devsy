package netlimit

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	sidecarUser        = 65532
	nextSuffix         = "-next"
	oldSuffix          = "-old"
	configName         = "egress.json"
	routesName         = "routes.json"
	profilePath        = "/etc/profile.d/zz-devsy-limit.sh"
	blockStart         = "# devsy-limit-start"
	blockEnd           = "# devsy-limit-end"
	readyMessage       = "egress proxy listening"
	readyWait          = 30 * time.Second
	readyPoll          = 200 * time.Millisecond
	defaultNet         = "bridge"
	limitNetworkPrefix = "devsy-limit-"
)

var ErrNoProxy = errors.New(
	"the workspace's network proxy is gone; run 'devsy workspace limit' again with your hosts and keys",
)

func (s *State) Network() string { return limitNetworkPrefix + strings.ToLower(s.UID) }

func (s *State) Sidecar() string { return s.Network() + "-proxy" }

type Request struct {
	State     *State
	Container string
	Image     string
	Routes    []egress.Route
}

func Check(ctx context.Context, d Docker, r Request) error {
	if err := checkEngine(ctx, d); err != nil {
		return err
	}
	found, err := inspect(ctx, d, r.Container)
	if err != nil {
		return err
	}
	if err := errors.Join(found.safe(ctx, d), found.holds(r.Routes)); err != nil {
		return err
	}
	if err := readable(ctx, d, r.Container, r.Routes); err != nil {
		return err
	}
	r.State.remember(found)
	return nil
}

func Confine(ctx context.Context, d Docker, state *State, id string) error {
	found, err := inspect(ctx, d, id)
	if err != nil {
		return err
	}
	return confinement{docker: d, state: state, id: id}.apply(ctx, found)
}

func Lift(ctx context.Context, d Docker, state *State, id string) error {
	err := Unset(ctx, d, id)
	if err == nil {
		err = Reopen(ctx, d, state, id)
	}
	if err == nil {
		err = remove(ctx, d, state.Sidecar())
	}
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		return errors.Join(err, Confine(ctx, d, state, id))
	}
	if err := removeProxyLeftovers(ctx, d, state.Sidecar()); err != nil {
		log.Warnf("remove leftover network proxies: %v", err)
	}
	return nil
}

func StartProxy(ctx context.Context, d Docker, state *State) error {
	return startProxy(ctx, d, state.Sidecar())
}

func startProxy(ctx context.Context, d Docker, name string) error {
	if _, err := d.Run(ctx, nil, "start", name); err != nil {
		return fmt.Errorf("%w (%s)", ErrNoProxy, err.Error())
	}
	return nil
}

func Attach(ctx context.Context, d Docker, state *State, id string) error {
	if err := StartProxy(ctx, d, state); err != nil {
		return err
	}
	found, err := inspect(ctx, d, id)
	if err != nil {
		return err
	}
	routes, err := proxyRoutes(ctx, d, state)
	if err != nil {
		return err
	}
	if err := errors.Join(found.safe(ctx, d), found.holds(routes)); err != nil {
		return err
	}
	if err := readable(ctx, d, id, routes); err != nil {
		return err
	}
	state.remember(found)
	return confinement{docker: d, state: state, id: id}.apply(ctx, found)
}

func proxyRoutes(ctx context.Context, d Docker, state *State) ([]egress.Route, error) {
	if len(state.Keys) == 0 {
		return nil, nil
	}
	archive, err := d.Run(ctx, nil, "cp", state.Sidecar()+":/"+routesName, "-")
	if err != nil {
		return nil, errors.Join(ErrNoProxy, err)
	}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if err != nil {
			return nil, ErrNoProxy
		}
		if header.Name == routesName {
			break
		}
	}
	var routes []egress.Route
	if err := json.NewDecoder(reader).Decode(&routes); err != nil {
		return nil, ErrNoProxy
	}
	return routes, nil
}

func (s *State) remember(found *container) {
	for name := range found.NetworkSettings.Networks {
		if name != s.Network() && name != "none" && !slices.Contains(s.Open, name) {
			s.Open = append(s.Open, name)
		}
	}
	slices.Sort(s.Open)
}

type confinement struct {
	docker Docker
	state  *State
	id     string
}

func (c confinement) apply(ctx context.Context, found *container) error {
	workspace := dockerShell(c.docker, c.id)
	if err := workspace.writeEnvironment(ctx, Environment(c.state.Keys)); err != nil {
		return err
	}
	limited := c.state.Network()
	if _, joined := found.NetworkSettings.Networks[limited]; !joined {
		if _, err := c.docker.Run(ctx, nil, "network", "connect", limited, c.id); err != nil {
			return err
		}
	}
	for name := range found.NetworkSettings.Networks {
		if name == limited {
			continue
		}
		_, err := c.docker.Run(ctx, nil, "network", "disconnect", "--force", name, c.id)
		if err != nil {
			return fmt.Errorf("the workspace is not limited, it is still on network %s: %w",
				name, err)
		}
	}
	return nil
}

func ensureNetwork(ctx context.Context, d Docker, state *State) (string, error) {
	subnet := []string{
		"network", "inspect", "--format",
		"{{.Internal}} {{range .IPAM.Config}}{{.Subnet}} {{end}}", state.Network(),
	}
	raw, err := d.Run(ctx, nil, subnet...)
	if err != nil {
		_, err = d.Run(ctx, nil, "network", "create", "--internal",
			"--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated",
			"--label", "sh.devsy.limit="+state.UID, state.Network())
		if err != nil {
			return "", err
		}
		if raw, err = d.Run(ctx, nil, subnet...); err != nil {
			return "", err
		}
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 2 || fields[0] != "true" {
		return "", fmt.Errorf("network %s is not the internal network Devsy made", state.Network())
	}
	return fields[1], nil
}

func ReplaceProxy(ctx context.Context, d Docker, r Request) error {
	subnet, err := ensureNetwork(ctx, d, r.State)
	if err != nil {
		return err
	}
	files, err := sidecarFiles(r, subnet)
	if err != nil {
		return err
	}
	next := r.State.Sidecar() + nextSuffix
	_ = remove(ctx, d, next)
	err = (sidecarSpec{Request: r, name: next, files: files}).start(ctx, d)
	if err == nil {
		err = swap(ctx, d, r.State.Sidecar())
	}
	if err != nil {
		_ = remove(context.WithoutCancel(ctx), d, next)
	}
	return err
}

func swap(ctx context.Context, d Docker, name string) error {
	next, old := name+nextSuffix, name+oldSuffix
	_ = remove(ctx, d, old)
	_, err := d.Run(ctx, nil, "rename", name, old)
	kept := err == nil
	if ignoreMissing(err) != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	restore := func(cause error) error {
		if !kept {
			return cause
		}
		_, err := d.Run(ctx, nil, "rename", old, name)
		return errors.Join(cause, err)
	}
	if _, err := d.Run(ctx, nil, "rename", next, name); err != nil {
		return restore(err)
	}
	if err := remove(ctx, d, old); err != nil {
		_, renameErr := d.Run(ctx, nil, "rename", name, next)
		return restore(errors.Join(err, renameErr))
	}
	return nil
}

func remove(ctx context.Context, d Docker, name string) error {
	_, err := d.Run(ctx, nil, "rm", "--force", name)
	return ignoreMissing(err)
}

type sidecarSpec struct {
	Request

	name  string
	files []byte
}

func (r sidecarSpec) start(ctx context.Context, d Docker) error {
	name, files := r.name, r.files
	_, err := d.Run(ctx, nil, "create", "--name", name,
		"--label", "sh.devsy.limit="+r.State.UID,
		"--network", r.State.Network(), "--network-alias", ProxyHost,
		"--user", fmt.Sprintf("%d:%d", sidecarUser, sidecarUser),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--memory", "128m", "--pids-limit", "128", "--restart", "unless-stopped",
		"--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=4m",
		"--env", "HOME=/tmp", "--env", "DEVSY_DISABLE_TELEMETRY=true",
		"--entrypoint", "/devsy", r.Image,
		"internal", "egress-proxy", "--config", "/"+configName)
	if err != nil {
		return err
	}
	if _, err := d.Run(ctx, bytes.NewReader(files), "cp", "--archive", "-", name+":/"); err != nil {
		return err
	}
	if _, err := d.Run(ctx, nil, "network", "connect", defaultNet, name); err != nil {
		return err
	}
	if _, err := d.Run(ctx, nil, "start", name); err != nil {
		return err
	}
	return waitReady(ctx, d, name)
}

func sidecarFiles(r Request, subnet string) ([]byte, error) {
	settings := sidecar.Config{
		Version: sidecar.ConfigVersion, SessionID: "workspace",
		BindNetwork: subnet, BindPort: proxyPort, LogDecisions: true,
		Egress:     poolconfig.Egress{Default: poolconfig.EgressDeny, Allow: r.State.Allow},
		AlwaysDeny: []string{subnet},
	}
	contents := map[string]any{configName: &settings}
	if len(r.Routes) > 0 {
		settings.RoutesFile = "/" + routesName
		contents[routesName] = r.Routes
	}
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		data, err := json.Marshal(contents[name])
		if err != nil {
			return nil, err
		}
		header := &tar.Header{
			Name: name, Mode: 0o400, Size: int64(len(data)),
			Uid: sidecarUser, Gid: sidecarUser, Typeflag: tar.TypeReg,
		}
		if err := writer.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := writer.Write(data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func waitReady(ctx context.Context, d Docker, name string) error {
	ctx, cancel := context.WithTimeout(ctx, readyWait)
	defer cancel()
	for {
		logs, err := d.Run(ctx, nil, "logs", name)
		if err != nil {
			return err
		}
		if bytes.Contains(logs, []byte(readyMessage)) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf(
				"the network proxy did not start: %s",
				strings.TrimSpace(string(logs)),
			)
		case <-time.After(readyPoll):
		}
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

type rootShell func(ctx context.Context, script, input string) error

func dockerShell(docker Docker, id string) rootShell {
	return func(ctx context.Context, script, input string) error {
		_, err := docker.Run(ctx, strings.NewReader(input),
			"exec", "--interactive", "--user", "0", id, "sh", "-c", script)
		return err
	}
}

// RootShell runs a script as root inside a sandbox with input on stdin.
type RootShell func(ctx context.Context, script, input string) error

// WriteEnvironment sets the limit variables in a sandbox.
func WriteEnvironment(ctx context.Context, shell RootShell, env map[string]string) error {
	return rootShell(shell).writeEnvironment(ctx, env)
}

// ClearEnvironment removes the limit variables from a sandbox.
func ClearEnvironment(ctx context.Context, shell RootShell) error {
	return rootShell(shell).clear(ctx)
}

func (r rootShell) writeEnvironment(ctx context.Context, env map[string]string) error {
	var profile, etc, plain strings.Builder
	etc.WriteString(blockStart + "\n")
	for _, name := range slices.Sorted(maps.Keys(env)) {
		profile.WriteString("export " + name + "=" + shellQuote(env[name]) + "\n")
		etc.WriteString(name + "=\"" + env[name] + "\"\n")
		plain.WriteString(name + "=" + env[name] + "\n")
	}
	etc.WriteString(blockEnd + "\n")
	if err := r.run(ctx,
		"mkdir -p /etc/profile.d && cat > "+profilePath, profile.String()); err != nil {
		return err
	}
	if err := r.run(ctx,
		"mkdir -p /etc/devsy && cat > "+config.LimitEnvFile, plain.String()); err != nil {
		return err
	}
	return r.run(ctx, clearBlock+" && cat >> /etc/environment", etc.String())
}

var clearBlock = "touch /etc/environment && sed '/^" + blockStart + "$/,/^" + blockEnd +
	"$/d' /etc/environment > /tmp/.devsy-environment && " +
	"cat /tmp/.devsy-environment > /etc/environment && rm /tmp/.devsy-environment"

func (r rootShell) clear(ctx context.Context) error {
	return r.run(ctx, "rm -f "+profilePath+" "+config.LimitEnvFile+" && "+clearBlock, "")
}

func (r rootShell) run(ctx context.Context, script, input string) error {
	if err := r(ctx, script, input); err != nil {
		return fmt.Errorf("set the proxy variables in the workspace: %w", err)
	}
	return nil
}

func Reopen(ctx context.Context, d Docker, state *State, id string) error {
	found, err := inspect(ctx, d, id)
	if err != nil {
		return err
	}
	open := state.Open
	if len(open) == 0 {
		open = []string{defaultNet}
	}
	for _, name := range open {
		if _, joined := found.NetworkSettings.Networks[name]; joined {
			continue
		}
		if _, err := d.Run(ctx, nil, "network", "connect", name, id); err != nil {
			return err
		}
	}
	limited := state.Network()
	if _, joined := found.NetworkSettings.Networks[limited]; !joined {
		return nil
	}
	_, err = d.Run(ctx, nil, "network", "disconnect", "--force", limited, id)
	return err
}

func Unset(ctx context.Context, d Docker, id string) error {
	return dockerShell(d, id).clear(ctx)
}

func Discard(ctx context.Context, d Docker, state *State) error {
	return errors.Join(RemoveProxy(ctx, d, state), RemoveNetwork(ctx, d, state))
}

func RemoveProxy(ctx context.Context, d Docker, state *State) error {
	name := state.Sidecar()
	return errors.Join(remove(ctx, d, name), removeProxyLeftovers(ctx, d, name))
}

func removeProxyLeftovers(ctx context.Context, d Docker, name string) error {
	return errors.Join(remove(ctx, d, name+nextSuffix), remove(ctx, d, name+oldSuffix))
}

func RemoveNetwork(ctx context.Context, d Docker, state *State) error {
	_, err := d.Run(ctx, nil, "network", "rm", state.Network())
	return ignoreMissing(err)
}

func ignoreMissing(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	fromDocker := strings.Contains(message, "Error response from daemon") &&
		strings.Contains(message, "not found")
	if fromDocker || strings.Contains(message, "No such container") {
		return nil
	}
	return err
}

type Refusal struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type Report struct {
	Running bool      `json:"running"`
	Refused []Refusal `json:"refused"`
}

func Inspect(ctx context.Context, d Docker, state *State) (Report, error) {
	report := Report{Refused: []Refusal{}}
	running, err := d.Run(ctx, nil,
		"container", "inspect", "--format", "{{.State.Running}}", state.Sidecar())
	if err != nil {
		return report, ignoreMissing(err)
	}
	report.Running = strings.TrimSpace(string(running)) == "true"
	logs, err := d.Run(ctx, nil, "logs", "--tail", "2000", state.Sidecar())
	if err != nil {
		return report, err
	}
	report.Refused = Refusals(logs)
	return report, nil
}

// Refusals counts the refused connections in a proxy log.
func Refusals(logs []byte) []Refusal {
	found := []Refusal{}
	for line := range bytes.Lines(logs) {
		var entry struct {
			Message string `json:"msg"`
			Refusal
		}
		if json.Unmarshal(line, &entry) != nil || entry.Message != sidecar.RefusedMessage {
			continue
		}
		at := slices.IndexFunc(found, func(r Refusal) bool {
			return r.Host == entry.Host && r.Port == entry.Port && r.Reason == entry.Reason
		})
		if at < 0 {
			entry.Count = 1
			found = append(found, entry.Refusal)
			continue
		}
		found[at].Count++
	}
	return found
}
