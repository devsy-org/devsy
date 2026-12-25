package docker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	dockerclient "github.com/docker/docker/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	readID      = strings.Repeat("a", idLength)
	otherReadID = strings.Repeat("b", idLength)
	readDigest  = imageDigestPrefix + readID
)

type fakeReadAPI struct {
	err   error
	lists []string
}

func (f *fakeReadAPI) ContainerList(
	_ context.Context, opts container.ListOptions,
) ([]container.Summary, error) {
	labels := opts.Filters.Get("label")
	slices.Sort(labels)
	f.lists = append(f.lists, strings.Join(labels, ","))
	return []container.Summary{{ID: otherReadID}, {ID: readID}}, f.err
}

func (f *fakeReadAPI) ContainerInspectWithRaw(
	_ context.Context, id string, _ bool,
) (container.InspectResponse, []byte, error) {
	state := &container.State{Running: id == readID}
	base := &container.ContainerJSONBase{State: state}
	raw := "{\n  \"Id\": \"" + id + "\"\n}\n"
	return container.InspectResponse{ContainerJSONBase: base}, []byte(raw), f.err
}

func (f *fakeReadAPI) NetworkList(
	context.Context, network.ListOptions,
) ([]network.Summary, error) {
	return []network.Summary{{ID: readID, Name: "b"}, {ID: otherReadID, Name: "a"}}, f.err
}

func (f *fakeReadAPI) NetworkInspectWithRaw(
	_ context.Context, id string, _ network.InspectOptions,
) (network.Inspect, []byte, error) {
	return network.Inspect{}, []byte(`{"Id": "` + id + `"}`), f.err
}

func (f *fakeReadAPI) Info(context.Context) (system.Info, error) {
	return system.Info{OperatingSystem: "Some Linux", DefaultRuntime: "runc"}, f.err
}

func (f *fakeReadAPI) ServerVersion(context.Context) (types.Version, error) {
	return types.Version{Version: "29.1.0"}, f.err
}

func (f *fakeReadAPI) ImageInspect(
	ctx context.Context, id string, opts ...dockerclient.ImageInspectOption,
) (image.InspectResponse, error) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Id": "` + id + `", "Config": {"User": "vscode"}}`))
	}))
	defer server.Close()
	client, err := dockerclient.NewClientWithOpts(
		dockerclient.WithHost("tcp://"+server.Listener.Addr().String()),
		dockerclient.WithVersion("1.51"),
	)
	if err != nil {
		return image.InspectResponse{}, err
	}
	found, err := client.ImageInspect(ctx, id, opts...)
	return found, errors.Join(err, f.err)
}

func readsWith(api *fakeReadAPI) *APIReads {
	return &APIReads{open: func(context.Context) (readAPI, error) { return api, nil }}
}

func TestAPIReadsAnswerInTheCLIsFormat(t *testing.T) {
	api := &fakeReadAPI{}
	reads := readsWith(api)
	for _, c := range []struct {
		want string
		args []string
	}{
		{otherReadID + "\n" + readID + "\n", []string{
			nounContainer, "ls", flagAll, flagQuiet, flagNoTrunc,
			flagFilter, "label=devsy.sh/pool=p", flagFilter, "label=x=y=z",
		}},
		{otherReadID + "\n" + readID + "\n", []string{kindNetwork, "ls", flagQuiet, flagNoTrunc}},
		{`{"Id":"` + readID + `"}` + "\n" + `{"Id":"` + otherReadID + `"}` + "\n", []string{
			nounContainer, verbImageInspect, flagFormat, formatJSON, "--", readID, otherReadID,
		}},
		{`[{"Id":"` + readID + `"}]` + "\n", []string{nounContainer, verbImageInspect, "--", readID}},
		{"true\n", []string{nounContainer, verbImageInspect, flagFormat, formatRunning, "--", readID}},
		{"false\n", []string{nounContainer, verbImageInspect, flagFormat, formatRunning, "--", otherReadID}},
		{`{"Id":"` + readID + `"}` + "\n", []string{
			kindNetwork, verbImageInspect, flagFormat, formatJSON, "--", readID,
		}},
		{"29.1.0\n", []string{verbVersion, flagFormat, formatServerVersion}},
		{"Some Linux\n", []string{verbInfo, flagFormat, formatOS}},
		{"runc\n", []string{verbInfo, flagFormat, formatRuntime}},
		{readDigest + "\n", []string{
			nounImage, verbImageInspect, flagFormat, formatImageID, "--", readDigest,
		}},
		{`{"User":"vscode"}` + "\n", []string{
			nounImage, verbImageInspect, flagFormat, formatImageConfig, "--", readDigest,
		}},
		{`[{"Id":"` + readDigest + `","Config":{"User":"vscode"}}]` + "\n", []string{
			nounImage, verbImageInspect, "--", readDigest,
		}},
	} {
		out, err := reads.Run(t.Context(), c.args...)
		require.NoError(t, err, c.args)
		assert.Equal(t, c.want, string(out), c.args)
	}
	assert.Equal(t, []string{"devsy.sh/pool=p,x=y=z"}, api.lists)
}

func TestAPIReadsLeaveEverythingElseToTheCLI(t *testing.T) {
	for _, args := range [][]string{
		{nounContainer, "rm", "--force", "--", readID},
		{nounContainer, "ls", flagQuiet, flagNoTrunc},
		{nounContainer, "ls", flagAll, flagQuiet, flagNoTrunc, flagFilter, "nofilter"},
		{nounContainer, "ls", flagAll, flagQuiet, flagNoTrunc, "--format", "x"},
		{nounContainer, verbImageInspect, flagFormat, "{{.Name}}", "--", readID},
		{nounContainer, verbImageInspect, flagFormat, formatJSON, "--", "by-name"},
		{nounContainer, verbImageInspect, "--", readID, otherReadID},
		{kindNetwork, verbImageInspect, "--", readID},
		{kindNetwork, "create", "--", "n"},
		{verbInfo},
		{verbInfo, flagFormat, "{{.Driver}}"},
		{nounImage, verbImageInspect, "--", "ubuntu:24.04"},
		{nounImage, verbImageInspect, "--", readDigest, readDigest},
	} {
		_, ok := parseRead(args)
		assert.False(t, ok, args)
	}
}

func TestAPIReadsFallBackWhenTheAPIFails(t *testing.T) {
	reads := readsWith(&fakeReadAPI{err: errors.New("no such container")})
	call, ok := parseRead([]string{nounContainer, verbImageInspect, "--", readID})
	require.True(t, ok)
	_, ok = reads.read(t.Context(), call)
	assert.False(t, ok)
	reads.open = func(context.Context) (readAPI, error) { return nil, errors.New("no docker") }
	reads.client = nil
	_, ok = reads.read(t.Context(), call)
	assert.False(t, ok)
}

func TestLiveWriterReportsEachWriteAndKeepsTheTail(t *testing.T) {
	var seen []string
	tail := &tailBuffer{limit: 4}
	w := liveWriter{tail: tail, stream: "stderr", output: func(stream string, data []byte) {
		seen = append(seen, stream+":"+string(data))
	}}
	for _, part := range []string{"abc", "", "def"} {
		n, err := w.Write([]byte(part))
		require.NoError(t, err)
		assert.Equal(t, len(part), n)
	}
	assert.Equal(t, []string{"stderr:abc", "stderr:def"}, seen)
	assert.Equal(t, "cdef", string(tail.bytes()))
	_, err := liveWriter{tail: tail}.Write([]byte("g"))
	require.NoError(t, err)
}
