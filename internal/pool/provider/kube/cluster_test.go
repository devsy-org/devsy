package kube_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

const (
	clusterName  = "devsy-pool-test"
	registryName = "devsy-pool-test-registry"
	registry     = "localhost:5001"
	namespace    = "agents"
	release      = "demo"
	nodeImage    = "kindest/node:v1.31.14"
	calico       = "https://raw.githubusercontent.com/projectcalico/calico/v3.30.3/manifests/calico.yaml"

	kindConfig = `kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry]
      config_path = "/etc/containerd/certs.d"
nodes:
  - role: control-plane
  - role: worker
networking:
  disableDefaultCNI: true
  podSubnet: 192.168.0.0/16
`

	poolFile = `apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata:
  name: demo
spec:
  source:
    repo: https://github.com/acme/api
    ref: main
  provider:
    name: docker
  capacity:
    maxConcurrent: 1
    maxQueued: 2
  lifecycle:
    spawnTimeout: 5m
    idleTimeout: 10m
    ttl: 1h
    jobTimeout: 5m
  egress:
    default: deny
    allow:
      - host: example.com
        ports: [443]
  agents:
    shell:
      command: [/bin/sh]
`

	job = `cat readme.txt
curl -sSk -m 10 https://example.com -o /dev/null && echo allowed-reached
curl -sS -m 10 https://example.org -o /dev/null || echo denied-refused
curl -sS -m 5 --noproxy '*' https://1.1.1.1 -o /dev/null || echo direct-blocked
curl -sSk -m 5 --noproxy '*' https://10.96.0.1 -o /dev/null || echo api-blocked
echo made > new.txt
`
)

type cluster struct {
	t          *testing.T
	dir        string
	kubeconfig string
}

func (c cluster) command(stdin, name string, args ...string) (string, error) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 G702 -- fixed test tools.
	cmd.Env = append(os.Environ(), "KUBECONFIG="+c.kubeconfig, "DEVSY_DISABLE_TELEMETRY=true",
		"DEVSY_HOME="+filepath.Join(c.dir, "home"))
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		c.t.Logf("%s %v: %v\n%s", name, args, err, stderr.String())
	}
	return stdout.String(), err
}

func (c cluster) run(name string, args ...string) string {
	c.t.Helper()
	out, err := c.command("", name, args...)
	require.NoError(c.t, err)
	return out
}

func (c cluster) write(name, content string) string {
	c.t.Helper()
	path := filepath.Join(c.dir, name)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(c.t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func (c cluster) create() {
	c.t.Helper()
	config := os.Getenv("DEVSY_POOL_KIND_CONFIG")
	if config == "" {
		config = c.write("kind.yaml", kindConfig)
	}
	c.t.Cleanup(func() {
		_, _ = c.command("", "kind", "delete", "cluster", "--name", clusterName)
		_, _ = c.command("", "docker", "rm", "--force", registryName)
	})
	c.run("docker", "run", "--detach", "--name", registryName,
		"--publish", "127.0.0.1:5001:5000", "registry:2")
	c.run("kind", "create", "cluster", "--name", clusterName, "--image", nodeImage,
		"--config", config, "--kubeconfig", c.kubeconfig)
	c.run("docker", "network", "connect", "kind", registryName)
	dir := "/etc/containerd/certs.d/" + registry
	for node := range strings.FieldsSeq(c.run("kind", "get", "nodes", "--name", clusterName)) {
		c.run("docker", "exec", node, "mkdir", "-p", dir)
		_, err := c.command(`[host."http://`+registryName+`:5000"]`+"\n",
			"docker", "exec", "-i", node, "cp", "/dev/stdin", dir+"/hosts.toml")
		require.NoError(c.t, err)
	}
	c.run("kubectl", "apply", "-f", calico)
	c.run("kubectl", "-n", "kube-system", "rollout", "status", "ds/calico-node", "--timeout=5m")
	c.run("kubectl", "wait", "--for=condition=Ready", "nodes", "--all", "--timeout=5m")
}

func (c cluster) buildImages(root string) map[string]any {
	c.t.Helper()
	binary := filepath.Join(c.dir, "devsy")
	c.run("env", "CGO_ENABLED=0", "go", "build", "-C", root, "-o", binary, ".")
	repo := filepath.Join(c.dir, "repo")
	c.write("repo/readme.txt", "from-the-checkout\n")
	c.write("repo/.devcontainer/devcontainer.json",
		`{"image":"mcr.microsoft.com/devcontainers/base:alpine"}`)
	c.run("git", "init", "--quiet", "--initial-branch=main", repo)
	c.run("git", "-C", repo, "add", "--all")
	c.run("git", "-C", repo, "-c", "user.email=test@example.com", "-c", "user.name=test",
		"commit", "--quiet", "--message=init")
	provider := c.run(binary, "pool", "build", "--file", c.write("pool.yaml", poolFile),
		"--local-checkout", repo, "--push", registry+"/pool")
	var pool map[string]any
	require.NoError(c.t, yaml.Unmarshal([]byte(poolFile), &pool))
	var built map[string]any
	require.NoError(c.t, yaml.Unmarshal([]byte(provider), &built))
	pool["spec"].(map[string]any)["provider"] = built["provider"]
	return pool
}

func (c cluster) install(root string, pool map[string]any) {
	c.t.Helper()
	values, err := yaml.Marshal(map[string]any{"pool": pool})
	require.NoError(c.t, err)
	c.run("helm", "install", release, filepath.Join(root, "charts", "devsy-pool"),
		"--namespace", namespace, "--create-namespace",
		"--values", c.write("values.yaml", string(values)))
	c.run("kubectl", "-n", namespace, "rollout", "status", "deploy/"+release, "--timeout=5m")
}

func (c cluster) controller(stdin string, args ...string) string {
	c.t.Helper()
	out, err := c.command(stdin, "kubectl", append(
		[]string{"exec", "-i", "-n", namespace, "deploy/" + release, "--"}, args...)...)
	require.NoError(c.t, err)
	return out
}

func TestPoolOnACluster(t *testing.T) {
	if os.Getenv("DEVSY_POOL_CLUSTER") == "" {
		t.Skip("set DEVSY_POOL_CLUSTER=1 to create a kind cluster and run a pool on it")
	}
	root, err := filepath.Abs("../../../..")
	require.NoError(t, err)
	c := cluster{t: t, dir: t.TempDir()}
	c.kubeconfig = filepath.Join(c.dir, "kubeconfig")
	c.create()
	c.install(root, c.buildImages(root))

	out := c.controller(job, "/devsy", "pool", "run", release, "--agent", "shell",
		"--prompt-file", "-", "--patch", "/tmp/changes.patch")
	for _, want := range []string{
		"from-the-checkout", "allowed-reached", "denied-refused", "direct-blocked", "api-blocked",
	} {
		require.Contains(t, out, want)
	}
	require.Contains(t, c.controller("", "cat", "/tmp/changes.patch"), "+made")
	require.Eventually(t, func() bool {
		left := c.run("kubectl", "-n", namespace, "get", "pods,networkpolicies",
			"--selector", "devsy.sh/pool=demo", "--output", "name")
		return strings.TrimSpace(left) == ""
	}, 2*time.Minute, 2*time.Second, "the session's objects remain")
}
