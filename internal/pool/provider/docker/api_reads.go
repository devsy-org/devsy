package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	dockerclient "github.com/docker/docker/client"
)

const (
	formatJSON    = "{{json .}}"
	formatRunning = "{{.State.Running}}"
	flagFilter    = "--filter"
)

type readAPI interface {
	ContainerList(context.Context, container.ListOptions) ([]container.Summary, error)
	ContainerInspectWithRaw(
		context.Context, string, bool,
	) (container.InspectResponse, []byte, error)
	NetworkList(context.Context, network.ListOptions) ([]network.Summary, error)
	NetworkInspectWithRaw(
		context.Context, string, network.InspectOptions,
	) (network.Inspect, []byte, error)
	Info(context.Context) (system.Info, error)
	ServerVersion(context.Context) (types.Version, error)
	ImageInspect(
		context.Context, string, ...dockerclient.ImageInspectOption,
	) (image.InspectResponse, error)
}

type APIReads struct {
	CLI

	mu     sync.Mutex
	client readAPI
	open   func(context.Context) (readAPI, error)
}

func NewAPIReads(cli CLI) *APIReads {
	return &APIReads{CLI: cli, open: openReadAPI}
}

func openReadAPI(ctx context.Context) (readAPI, error) {
	path, err := exec.LookPath("docker")
	if err != nil {
		return nil, err
	}
	invocation, err := hostdocker.NewDockerInvocation(&hostdocker.DockerHelper{DockerCommand: path})
	if err != nil {
		return nil, err
	}
	return hostdocker.NewClientWithInvocation(ctx, invocation)
}

func (r *APIReads) Run(ctx context.Context, args ...string) ([]byte, error) {
	if read, ok := parseRead(args); ok {
		if out, ok := r.read(ctx, read); ok {
			return out, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return r.CLI.Run(ctx, args...)
}

func (r *APIReads) api(ctx context.Context) (readAPI, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		client, err := r.open(ctx)
		if err != nil {
			return nil, false
		}
		r.client = client
	}
	return r.client, true
}

type readKind int

const (
	readContainerList readKind = iota
	readNetworkList
	readContainerJSON
	readContainerArray
	readContainerRunning
	readNetworkJSON
	readImageArray
	readImageID
	readImageConfig
	readServerVersion
	readOperatingSystem
	readDefaultRuntime
)

const (
	formatImageID       = "{{.Id}}"
	formatImageConfig   = "{{json .Config}}"
	formatServerVersion = "{{.Server.Version}}"
	formatOS            = "{{.OperatingSystem}}"
	formatRuntime       = "{{.DefaultRuntime}}"
	imageDigestPrefix   = "sha256:"
	verbVersion         = "version"
	verbInfo            = "info"
)

type readCall struct {
	kind    readKind
	ids     []string
	filters filters.Args
}

func parseRead(args []string) (readCall, bool) {
	if len(args) < 2 {
		return readCall{}, false
	}
	rest := args[2:]
	switch args[0] + " " + args[1] {
	case nounContainer + " ls":
		return parseList(readContainerList, rest, "--all", "--quiet", "--no-trunc")
	case kindNetwork + " ls":
		return parseList(readNetworkList, rest, "--quiet", "--no-trunc")
	case nounContainer + " " + verbImageInspect:
		return parseContainerInspect(rest)
	case kindNetwork + " " + verbImageInspect:
		return parseInspect(readNetworkJSON, rest, flagFormat, formatJSON)
	case nounImage + " " + verbImageInspect:
		return parseImageInspect(rest)
	default:
		return parseDaemonRead(args)
	}
}

func parseDaemonRead(args []string) (readCall, bool) {
	for kind, shape := range map[readKind][]string{
		readServerVersion:   {verbVersion, flagFormat, formatServerVersion},
		readOperatingSystem: {verbInfo, flagFormat, formatOS},
		readDefaultRuntime:  {verbInfo, flagFormat, formatRuntime},
	} {
		if slices.Equal(args, shape) {
			return readCall{kind: kind}, true
		}
	}
	return readCall{}, false
}

func parseImageInspect(rest []string) (readCall, bool) {
	for kind, flags := range map[readKind][]string{
		readImageArray:  {"--"},
		readImageID:     {flagFormat, formatImageID, "--"},
		readImageConfig: {flagFormat, formatImageConfig, "--"},
	} {
		refs, ok := cutPrefix(rest, flags)
		if !ok || len(refs) != 1 {
			continue
		}
		digest, ok := strings.CutPrefix(refs[0], imageDigestPrefix)
		return readCall{kind: kind, ids: refs}, ok && validID(digest)
	}
	return readCall{}, false
}

func parseContainerInspect(rest []string) (readCall, bool) {
	if call, ok := parseInspect(readContainerJSON, rest, flagFormat, formatJSON); ok {
		return call, true
	}
	if call, ok := parseInspect(readContainerRunning, rest, flagFormat, formatRunning); ok {
		return call, len(call.ids) == 1
	}
	call, ok := parseInspect(readContainerArray, rest)
	return call, ok && len(call.ids) == 1
}

func parseInspect(kind readKind, rest []string, flags ...string) (readCall, bool) {
	rest, ok := cutPrefix(rest, append(flags, "--"))
	invalid := func(id string) bool { return !validID(id) }
	if !ok || len(rest) == 0 || slices.ContainsFunc(rest, invalid) {
		return readCall{}, false
	}
	return readCall{kind: kind, ids: rest}, true
}

func parseList(kind readKind, rest []string, flags ...string) (readCall, bool) {
	rest, ok := cutPrefix(rest, flags)
	if !ok || len(rest)%2 != 0 {
		return readCall{}, false
	}
	call := readCall{kind: kind, filters: filters.NewArgs()}
	for pair := range slices.Chunk(rest, 2) {
		name, value, found := strings.Cut(pair[1], "=")
		if pair[0] != flagFilter || !found || name != strings.ToLower(strings.TrimSpace(name)) {
			return readCall{}, false
		}
		call.filters.Add(name, strings.TrimSpace(value))
	}
	return call, true
}

func cutPrefix(args, prefix []string) ([]string, bool) {
	if len(args) < len(prefix) || !slices.Equal(args[:len(prefix)], prefix) {
		return nil, false
	}
	return args[len(prefix):], true
}

func (r *APIReads) read(ctx context.Context, call readCall) ([]byte, bool) {
	api, ok := r.api(ctx)
	if !ok {
		return nil, false
	}
	var out bytes.Buffer
	var err error
	switch call.kind {
	case readContainerList:
		err = listContainers(ctx, api, call.filters, &out)
	case readNetworkList:
		err = listNetworks(ctx, api, call.filters, &out)
	case readImageArray, readImageID, readImageConfig:
		err = inspectImage(ctx, api, call, &out)
	case readServerVersion, readOperatingSystem, readDefaultRuntime:
		err = readDaemon(ctx, api, call.kind, &out)
	default:
		err = inspectAll(ctx, api, call, &out)
	}
	return out.Bytes(), err == nil && ctx.Err() == nil
}

func listContainers(ctx context.Context, api readAPI, args filters.Args, out *bytes.Buffer) error {
	found, err := api.ContainerList(ctx, container.ListOptions{All: true, Filters: args})
	for _, c := range found {
		out.WriteString(c.ID + "\n")
	}
	return err
}

func listNetworks(ctx context.Context, api readAPI, args filters.Args, out *bytes.Buffer) error {
	found, err := api.NetworkList(ctx, network.ListOptions{Filters: args})
	slices.SortStableFunc(found, func(a, b network.Summary) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, n := range found {
		out.WriteString(n.ID + "\n")
	}
	return err
}

func inspectAll(ctx context.Context, api readAPI, call readCall, out *bytes.Buffer) error {
	for _, id := range call.ids {
		raw, err := inspectOne(ctx, api, call.kind, id)
		if err != nil {
			return err
		}
		out.Write(raw)
		out.WriteString("\n")
	}
	return nil
}

func inspectOne(ctx context.Context, api readAPI, kind readKind, id string) ([]byte, error) {
	if kind == readNetworkJSON {
		_, raw, err := api.NetworkInspectWithRaw(ctx, id, network.InspectOptions{})
		return compact(raw, err)
	}
	state, raw, err := api.ContainerInspectWithRaw(ctx, id, false)
	switch {
	case err != nil:
		return nil, err
	case kind == readContainerJSON:
		return compact(raw, nil)
	case kind == readContainerArray:
		raw, err := compact(raw, nil)
		return slices.Concat([]byte("["), raw, []byte("]")), err
	case state.State == nil:
		return nil, errNoState
	default:
		return []byte(strconv.FormatBool(state.State.Running)), nil
	}
}

func compact(raw []byte, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = json.Compact(&out, raw)
	return out.Bytes(), err
}

func readDaemon(ctx context.Context, api readAPI, kind readKind, out *bytes.Buffer) error {
	var value string
	if kind == readServerVersion {
		version, err := api.ServerVersion(ctx)
		if err != nil {
			return err
		}
		value = version.Version
	} else {
		info, err := api.Info(ctx)
		if err != nil {
			return err
		}
		value = info.OperatingSystem
		if kind == readDefaultRuntime {
			value = info.DefaultRuntime
		}
	}
	out.WriteString(value + "\n")
	return requireValue(value)
}

func inspectImage(ctx context.Context, api readAPI, call readCall, out *bytes.Buffer) error {
	var raw bytes.Buffer
	found, err := api.ImageInspect(ctx, call.ids[0], dockerclient.ImageInspectWithRawResponse(&raw))
	if err != nil {
		return err
	}
	line, err := imageAnswer(call.kind, found.ID, raw.Bytes())
	out.Write(line)
	out.WriteString("\n")
	return err
}

func imageAnswer(kind readKind, id string, raw []byte) ([]byte, error) {
	switch kind {
	case readImageID:
		return []byte(id), requireValue(id)
	case readImageArray:
		body, err := compact(raw, nil)
		return slices.Concat([]byte("["), body, []byte("]")), err
	default:
		var fields struct {
			Config json.RawMessage `json:"Config"`
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		body, err := compact(fields.Config, nil)
		return body, errors.Join(err, requireValue(string(fields.Config)))
	}
}

func requireValue(value string) error {
	if value == "" {
		return errNoState
	}
	return nil
}

var errNoState = errors.New("docker API answer is not usable")
