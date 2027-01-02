package netlimit

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	engine        = "29.1.0"
	anthropic     = "anthropic"
	openai        = "openai"
	claude        = "claude"
	testContainer = "workspace-id"
	testValue     = "sk-test-real-value"
	openContainer = `[{"HostConfig":{"NetworkMode":"bridge"},"Config":{"Env":["A=b"]},` +
		`"NetworkSettings":{"Networks":{"bridge":{}}}}]`
)

type fakeDocker struct {
	inspect string
	environ string
	archive []byte
	version string
	failOn  string
	calls   []string
	copied  []byte
}

func (f *fakeDocker) Run(_ context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.failOn != "" && strings.HasPrefix(call, f.failOn) {
		return nil, errors.New("docker failed")
	}
	return f.answer(call, stdin)
}

func (f *fakeDocker) answer(call string, stdin io.Reader) ([]byte, error) {
	switch verb, _, _ := strings.Cut(call, " "); verb {
	case "version":
		return []byte(f.version), nil
	case "exec":
		if strings.Contains(call, "secrets-env") {
			return []byte(f.environ), nil
		}
	case "container":
		return []byte(f.inspect), nil
	case "network":
		return f.network(call)
	case "cp":
		return f.cp(stdin), nil
	case "logs":
		return []byte(`{"msg":"` + readyMessage + `"}`), nil
	}
	return nil, nil
}

func (f *fakeDocker) cp(stdin io.Reader) []byte {
	if stdin == nil {
		return f.archive
	}
	f.copied, _ = io.ReadAll(stdin)
	return nil
}

func (f *fakeDocker) network(call string) ([]byte, error) {
	if !strings.HasPrefix(call, "network inspect") {
		return nil, nil
	}
	if f.index("network create") < 0 {
		return nil, errors.New("not found")
	}
	return []byte("true 172.30.0.0/16 \n"), nil
}

func (f *fakeDocker) index(prefix string) int {
	return slices.IndexFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

func request(t *testing.T) Request {
	t.Helper()
	keys, err := ParseKeys([]string{anthropic})
	require.NoError(t, err)
	routes, err := Routes(keys, func(Key) (string, error) { return testValue + "\n", nil })
	require.NoError(t, err)
	return Request{
		State:     &State{UID: "Default-ab-123", Keys: keys},
		Container: testContainer, Image: "sha256:abc", Routes: routes,
	}
}

func apply(ctx context.Context, d Docker, r Request) error {
	if err := Check(ctx, d, r); err != nil {
		return err
	}
	if err := ReplaceProxy(ctx, d, r); err != nil {
		return err
	}
	return Confine(ctx, d, r.State, r.Container)
}

func TestApplyConfinesTheWorkspaceAfterTheProxyIsReady(t *testing.T) {
	d := &fakeDocker{inspect: openContainer, version: "29.1.0\n"}
	r := request(t)

	require.NoError(t, apply(t.Context(), d, r))

	ready := d.index("logs devsy-limit-default-ab-123-proxy-next")
	joined := d.index("network connect devsy-limit-default-ab-123 " + testContainer)
	left := d.index("network disconnect --force bridge " + testContainer)
	require.True(t, ready >= 0 && joined > ready && left > joined, d.calls)
	assert.Equal(t, []string{"bridge"}, r.State.Open)
	assert.GreaterOrEqual(t, d.index("network create --internal"), 0)
	for _, call := range d.calls {
		assert.NotContains(t, call, testValue)
	}
}

func TestApplyKeepsTheKeyInTheProxyOnly(t *testing.T) {
	d := &fakeDocker{inspect: openContainer, version: engine}

	require.NoError(t, apply(t.Context(), d, request(t)))

	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(d.copied))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, int64(0o400), header.Mode)
		files[header.Name] = string(data)
	}
	assert.Contains(t, files[routesName], testValue)
	assert.NotContains(t, files[configName], testValue)
	_, err := sidecar.Parse([]byte(files[configName]))
	assert.NoError(t, err)
}

func TestApplyRefusesAWorkspaceThatCouldGetOut(t *testing.T) {
	cases := map[string]string{
		"privileged":      `"HostConfig":{"Privileged":true}`,
		"another network": `"HostConfig":{"NetworkMode":"host"}`,
		"NET_ADMIN":       `"HostConfig":{"CapAdd":["CAP_NET_ADMIN"]}`,
		"control Docker":  `"Mounts":[{"Destination":"/var/run/docker.sock"}]`,
		"already has":     `"Config":{"Env":["OTHER=` + testValue + `"]}`,
	}
	for reason, settings := range cases {
		d := &fakeDocker{inspect: "[{" + settings + "}]", version: engine}

		err := apply(t.Context(), d, request(t))

		require.ErrorContains(t, err, reason)
		assert.NotContains(t, err.Error(), testValue)
		assert.Negative(t, d.index("create"), reason)
	}
}

func TestCheckRefusesRootlessPodmanMounts(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	for _, source := range []string{"/run/user/1000/podman", "/var/run/user/1000/podman"} {
		d := &fakeDocker{
			inspect: `[{"Mounts":[{"Source":"` + source + `","Destination":"/engine"}]}]`,
			version: engine,
		}

		err := Check(t.Context(), d, request(t))
		require.ErrorContains(t, err, "it can control Docker through /engine")
	}
}

func TestLiftLeavesWorkspaceOpenIfProxyCleanupFails(t *testing.T) {
	for _, suffix := range []string{nextSuffix, oldSuffix} {
		t.Run(suffix, func(t *testing.T) {
			state := &State{UID: "shop"}
			d := &fakeDocker{
				inspect: `[{"NetworkSettings":{"Networks":{"` + state.Network() + `":{}}}}]`,
				failOn:  "rm --force " + state.Sidecar() + suffix,
			}

			require.NoError(t, Lift(t.Context(), d, state, testContainer))

			assert.Contains(t, d.calls, "network connect bridge "+testContainer)
			disconnect := "network disconnect --force " + state.Network()
			assert.Contains(t, d.calls, disconnect+" "+testContainer)
			assert.Contains(t, d.calls, "rm --force "+state.Sidecar())
			assert.Negative(t, d.index("network connect "+state.Network()))
		})
	}
}

func TestApplyNeedsARecentEngine(t *testing.T) {
	d := &fakeDocker{inspect: openContainer, version: "27.5.0"}

	assert.ErrorContains(t, apply(t.Context(), d, request(t)), "28 or newer")
}

func TestApplyRemovesTheProxyWhenItCannotStart(t *testing.T) {
	d := &fakeDocker{inspect: openContainer, version: "29.0.0", failOn: "start "}

	require.Error(t, apply(t.Context(), d, request(t)))

	assert.Equal(t, "rm --force devsy-limit-default-ab-123-proxy-next", d.calls[len(d.calls)-1])
	assert.Negative(t, d.index("network disconnect"))
	assert.NotContains(t, d.calls, "rm --force devsy-limit-default-ab-123-proxy")
}

func TestAttachNeedsTheProxy(t *testing.T) {
	d := &fakeDocker{failOn: "start "}

	assert.ErrorIs(t, Attach(t.Context(), d, &State{UID: "a"}, testContainer), ErrNoProxy)
}

func TestParseHosts(t *testing.T) {
	rules, err := ParseHosts([]string{"Example.com", "example.com:80", "*.npmjs.org"})

	require.NoError(t, err)
	assert.Equal(t, []poolconfig.AllowRule{
		{Host: "example.com", Ports: []int{443, 80}},
		{Host: "*.npmjs.org", Ports: []int{443}},
	}, rules)
	for _, bad := range []string{"localhost", "10.0.0.1", "example.com:x", "metadata.goog"} {
		_, err := ParseHosts([]string{bad})
		assert.Error(t, err, bad)
	}
}

func TestParseKeys(t *testing.T) {
	keys, err := ParseKeys([]string{claude, openai + "=work"})

	require.NoError(t, err)
	assert.Equal(t, []Key{{Provider: claude}, {Provider: openai, Secret: "work"}}, keys)
	_, err = ParseKeys([]string{"nope"})
	require.ErrorContains(t, err, "unknown key")
	_, err = ParseKeys([]string{claude, anthropic})
	assert.ErrorContains(t, err, "only one")
}

func TestParseKeysRejectsMissingSecretName(t *testing.T) {
	for _, value := range []string{openai + "=", anthropic + "=  "} {
		keys, err := ParseKeys([]string{value})
		require.ErrorContains(t, err, "secret name")
		assert.Empty(t, keys)
	}
}

func TestEnvironmentHoldsNoKey(t *testing.T) {
	env := Environment([]Key{{Provider: openai}})

	assert.Equal(t, Placeholder, env["OPENAI_API_KEY"])
	assert.Equal(t, "http://devsy-proxy:3129/openai/v1", env["OPENAI_BASE_URL"])
	assert.Equal(t, "http://devsy-proxy:3128", env["HTTPS_PROXY"])
}

func TestRoutesRefusesAValueThatIsNotOneLine(t *testing.T) {
	_, err := Routes([]Key{{Provider: openai}}, func(Key) (string, error) {
		return "a\nb", nil
	})

	assert.ErrorContains(t, err, "one non-empty line")
}

func TestRefusalsAreCounted(t *testing.T) {
	line := `{"msg":"` + sidecar.RefusedMessage + `","host":"a.example","port":443,` +
		`"reason":"` + string(egress.NotAllowed) + `"}` + "\n"

	found := Refusals([]byte("noise\n" + line + line))

	assert.Equal(t, []Refusal{
		{Host: "a.example", Port: 443, Reason: "not_allowed", Count: 2},
	}, found)
}

func TestStateCoversItsKeyVariables(t *testing.T) {
	state := &State{Keys: []Key{{Provider: anthropic}}}

	assert.True(t, state.Covers("ANTHROPIC_API_KEY"))
	assert.True(t, state.Covers("ANTHROPIC_BASE_URL"))
	assert.False(t, state.Covers("OPENAI_API_KEY"))
}

func TestApplyRefusesAKeyTheWorkspaceCanAlreadyRead(t *testing.T) {
	d := &fakeDocker{inspect: openContainer, version: engine, environ: "K=" + testValue}

	err := apply(t.Context(), d, request(t))

	require.ErrorContains(t, err, "as a secret")
	assert.NotContains(t, err.Error(), testValue)
	for _, call := range d.calls {
		assert.NotContains(t, call, testValue)
	}
	assert.Negative(t, d.index("create"))
}

func TestAttachRefusesAHeldKeyTheWorkspaceCanRead(t *testing.T) {
	r := request(t)
	d := &fakeDocker{inspect: openContainer, version: engine}
	require.NoError(t, apply(t.Context(), d, r))

	recreated := &fakeDocker{
		inspect: `[{"Config":{"Env":["K=` + testValue + `"]}}]`, archive: d.copied,
	}
	err := Attach(t.Context(), recreated, r.State, testContainer)

	require.ErrorContains(t, err, "already has")
	assert.NotContains(t, err.Error(), testValue)
	assert.Negative(t, recreated.index("network connect"))
}

func TestMountsThatExposeARuntimeSocket(t *testing.T) {
	for _, source := range []string{
		"/", "/var", "/var/run", "/run", "/run/containerd", "/run/user/1000",
		"/var/run/docker.sock",
	} {
		assert.True(t, exposesSocket(source), source)
	}
	for _, source := range []string{"", "/var/lib/docker/volumes/a/_data", "/srv/project"} {
		assert.False(t, exposesSocket(source), source)
	}
}

func TestReplaceKeepsTheOldProxyWhenTheSwapFails(t *testing.T) {
	name := "devsy-limit-default-ab-123-proxy"
	for _, failOn := range []string{"rename " + name + "-next", "rm --force " + name + "-old"} {
		d := &fakeDocker{version: engine, failOn: failOn}

		require.Error(t, ReplaceProxy(t.Context(), d, request(t)), failOn)

		assert.GreaterOrEqual(t, d.index("rename "+name+"-old "+name), 0, failOn)
		assert.Equal(t, "rm --force "+name+"-next", d.calls[len(d.calls)-1], failOn)
	}
}

func TestLiftRestoresTheLimitWhenItFails(t *testing.T) {
	state := &State{UID: "a", Open: []string{defaultNet}}
	d := &fakeDocker{inspect: openContainer, failOn: "rm --force devsy-limit-a-proxy"}

	require.Error(t, Lift(t.Context(), d, state, testContainer))

	assert.GreaterOrEqual(t, d.index("network connect devsy-limit-a "+testContainer), 0)
}

func TestXAIKeyIsAddedOutsideTheWorkspace(t *testing.T) {
	keys, err := ParseKeys([]string{"xai"})
	require.NoError(t, err)
	routes, err := Routes(keys, func(Key) (string, error) { return testValue, nil })
	require.NoError(t, err)

	assert.Equal(t, "XAI_API_KEY", keys[0].Variable())
	assert.Equal(t, "https://api.x.ai", routes[0].Upstream)
	assert.Equal(t, "GROK_XAI_API_BASE_URL", presets["xai"].baseURL)
	assert.Equal(t, "/v1", presets["xai"].basePath)
}

func TestSandboxStatePointsAtTheLoopbackForwarder(t *testing.T) {
	state := &State{Sandbox: true, Keys: []Key{{Provider: "openai"}}}

	env := state.Environment()

	assert.Equal(t, "http://127.0.0.1:3128", env["HTTPS_PROXY"])
	assert.Equal(t, "http://127.0.0.1:3128/openai/v1", env["OPENAI_BASE_URL"])
}
