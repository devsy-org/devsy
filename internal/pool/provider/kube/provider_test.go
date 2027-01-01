package kube_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/kube"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/suite"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

const (
	runArg        = "run"
	testPool      = "team"
	testNamespace = "pools"
	policyKind    = "network_policy"
)

type fakeTransport struct {
	report []byte
	argv   []string
	stdout string
	code   int
}

func (f *fakeTransport) Stream(
	_ context.Context, _ string, argv []string, streams kube.Streams,
) (int, error) {
	if argv[0] == "/devsy" {
		return 0, errors.New("no relay in this test")
	}
	f.argv = argv
	_, err := io.WriteString(streams.Out, f.stdout)
	return f.code, err
}

func (f *fakeTransport) Logs(context.Context, string) ([]byte, error) { return f.report, nil }

type ProviderSuite struct {
	suite.Suite
	client    *fake.Clientset
	transport *fakeTransport
	p         *kube.Provider
	id        string
}

func TestProviderSuite(t *testing.T) { suite.Run(t, new(ProviderSuite)) }

func (s *ProviderSuite) SetupTest() {
	s.client = fake.NewClientset()
	var uid atomic.Int64
	s.client.PrependReactor("create", "*",
		func(action clienttesting.Action) (bool, runtime.Object, error) {
			object := action.(clienttesting.CreateAction).GetObject()
			object.(metav1.Object).SetUID(types.UID(strconv.FormatInt(uid.Add(1), 10)))
			if pod, ok := object.(*corev1.Pod); ok {
				pod.Status.PodIP = "10.1.2.3"
				pod.Status.Phase = corev1.PodRunning
				if pod.Labels[provider.LabelRole] == provider.RoleProbe {
					pod.Status.Phase = corev1.PodSucceeded
				}
			}
			return false, nil, nil
		})
	s.transport = &fakeTransport{report: s.report(probe.Blocked)}
	s.p = kube.New(kube.Config{
		Client: s.client, Transport: s.transport, Namespace: testNamespace,
		StateDir: s.T().TempDir(),
		Ready:    func(context.Context, string) error { return nil },
	})
	id, err := session.NewID(testPool)
	s.Require().NoError(err)
	s.id = id
}

func (s *ProviderSuite) TearDownTest() {
	s.Require().NoError(s.p.Reclaim(context.Background(), testPool, s.id))
}

func (s *ProviderSuite) TestSpawnCreatesConfigAndPoliciesOnce() {
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, s.spec()))
	s.ElementsMatch([]string{policyKind, policyKind, "config"}, s.kinds())
	s.Require().ErrorIs(s.p.Spawn(ctx, s.spec()), provider.ErrExists)
}

func (s *ProviderSuite) TestSpawnNeedsEnforcedEgress() {
	spec := s.spec()
	spec.Egress = nil
	s.Require().ErrorIs(s.p.Spawn(s.T().Context(), spec), provider.ErrEgressUnsupported)
	s.Empty(s.kinds())
}

func (s *ProviderSuite) TestStartRunsALockedDownJob() {
	s.Require().NoError(s.p.Spawn(s.T().Context(), s.spec()))
	verdict, err := s.start()
	s.Require().NoError(err)
	s.Equal(provider.PolicyOK, verdict.Result)
	s.Contains(s.kinds(), "workspace")
	s.Contains(s.kinds(), "sidecar")
	s.NotContains(s.kinds(), "probe")
	job, err := s.client.CoreV1().Pods(testNamespace).
		Get(s.T().Context(), "devsy-"+s.id, metav1.GetOptions{})
	s.Require().NoError(err)
	s.False(*job.Spec.AutomountServiceAccountToken)
	s.Equal(corev1.DNSNone, job.Spec.DNSPolicy)
	s.Equal("10.1.2.3", job.Spec.HostAliases[0].IP)
	security := job.Spec.Containers[0].SecurityContext
	s.Equal([]corev1.Capability{"ALL"}, security.Capabilities.Drop)
	s.False(*security.AllowPrivilegeEscalation)
}

func (s *ProviderSuite) TestStartRefusesAClusterThatDoesNotEnforcePolicy() {
	s.transport.report = s.report(probe.Reached)
	s.Require().NoError(s.p.Spawn(s.T().Context(), s.spec()))
	verdict, err := s.start()
	s.Require().ErrorIs(err, provider.ErrPolicyFailed)
	s.Equal([]string{probe.DirectTCPv4}, verdict.Violations)
	s.ElementsMatch([]string{policyKind, policyKind, "config"}, s.kinds())
}

func (s *ProviderSuite) TestStartNeedsASpawnedSessionAndARecorder() {
	_, err := s.start()
	s.Require().ErrorIs(err, provider.ErrNotFound)
	s.Require().ErrorIs(
		s.p.Start(s.T().Context(), testPool, s.id, provider.StartOptions{}),
		provider.ErrPolicyRecorderRequired,
	)
}

func (s *ProviderSuite) TestExecBoundsOutputAndPassesEnvironment() {
	s.Require().NoError(s.p.Spawn(s.T().Context(), s.spec()))
	_, err := s.start()
	s.Require().NoError(err)
	s.transport.stdout, s.transport.code = "abcdef", 7
	result, err := s.p.Exec(s.T().Context(), testPool, s.id, provider.ExecRequest{
		Argv: []string{runArg}, Env: map[string]string{"B": "2", "A": "1"},
		Unset: []string{"C"}, MaxStdout: 3,
	})
	s.Require().NoError(err)
	s.Equal(7, result.ExitCode)
	s.Equal("def", string(result.Stdout))
	s.True(result.StdoutTruncated)
	s.Equal([]string{"env", "-u", "C", "A=1", "B=2", "run"}, s.transport.argv)
}

func (s *ProviderSuite) TestDeleteNeedsTheListedUID() {
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, s.spec()))
	listed, err := s.p.List(ctx, testPool)
	s.Require().NoError(err)
	stale := listed[0]
	stale.UID = "other"
	s.Require().NoError(s.p.Delete(ctx, testPool, stale))
	s.Len(s.kinds(), len(listed))
	s.Require().NoError(s.p.Delete(ctx, testPool, listed[0]))
	s.Len(s.kinds(), len(listed)-1)
	stale.UID = ""
	s.Require().ErrorIs(s.p.Delete(ctx, testPool, stale), provider.ErrUIDRequired)
}

func (s *ProviderSuite) TestExecStreamsEverythingAndUnsetWinsOverEnv() {
	s.Require().NoError(s.p.Spawn(s.T().Context(), s.spec()))
	_, err := s.start()
	s.Require().NoError(err)
	s.transport.stdout = "abcdef"
	var streamed []byte
	_, err = s.p.Exec(s.T().Context(), testPool, s.id, provider.ExecRequest{
		Argv: []string{
			runArg,
		},
		Env:       map[string]string{"A": "1"},
		Unset:     []string{"A"},
		MaxStdout: 3,
		Output:    func(_ string, data []byte) { streamed = append(streamed, data...) },
	})
	s.Require().NoError(err)
	s.Equal("abcdef", string(streamed))
	s.Equal([]string{"env", "-u", "A", runArg}, s.transport.argv)
}

func (s *ProviderSuite) report(internet string) []byte {
	report := probe.Report{V: 1, Checks: []probe.CheckResult{
		{Name: probe.ProxyTCP, Result: probe.Reached},
		{Name: probe.ProxyClosed, Result: probe.Blocked},
		{Name: probe.DirectTCPv4, Result: internet},
		{Name: probe.DirectTCPv6, Result: probe.Blocked},
		{Name: probe.MetadataTCP, Result: probe.Blocked},
		{Name: probe.DNSPublicUDP, Result: probe.Blocked},
	}}
	out, err := json.Marshal(report)
	s.Require().NoError(err)
	return out
}

func (s *ProviderSuite) spec() provider.Spec {
	return testSpec(testPool, s.id)
}

func (s *ProviderSuite) start() (provider.PolicyVerdict, error) {
	var verdict provider.PolicyVerdict
	err := s.p.Start(s.T().Context(), testPool, s.id, provider.StartOptions{
		Policy: func(_ context.Context, v provider.PolicyVerdict) error {
			verdict = v
			return nil
		},
	})
	return verdict, err
}

func (s *ProviderSuite) kinds() []string {
	listed, err := s.p.List(s.T().Context(), testPool)
	s.Require().NoError(err)
	var out []string
	for _, r := range listed {
		s.Equal(s.id, r.Labels[provider.LabelSession])
		out = append(out, r.Kind)
	}
	return out
}

func testSpec(pool, id string) provider.Spec {
	return provider.Spec{
		Pool: pool, Session: id, Image: "docker.io/library/job:test",
		Egress: &provider.EgressSpec{
			Image: "docker.io/library/proxy:test",
			Config: sidecar.Config{
				Version: sidecar.ConfigVersion,
				Egress: poolconfig.Egress{Default: "deny", Allow: []poolconfig.AllowRule{
					{Host: "example.com", Ports: []int{443}},
				}},
			},
		},
	}
}
