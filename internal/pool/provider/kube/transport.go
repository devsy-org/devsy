package kube

import (
	"context"
	"errors"

	driver "github.com/devsy-org/devsy/internal/driver/kubernetes"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/util/exec"
)

type clusterTransport struct {
	client    *driver.Client
	namespace string
}

func NewTransport(client *driver.Client, namespace string) Transport {
	return clusterTransport{client: client, namespace: namespace}
}

func (t clusterTransport) Stream(
	ctx context.Context, pod string, argv []string, streams Streams,
) (int, error) {
	err := t.client.Exec(ctx, &driver.ExecStreamOptions{
		Pod: pod, Namespace: t.namespace, Command: argv,
		Stdin: streams.In, Stdout: streams.Out, Stderr: streams.Err,
	})
	if exit, ok := errors.AsType[exec.CodeExitError](err); ok {
		return exit.Code, nil
	}
	return 0, err
}

func (t clusterTransport) Logs(ctx context.Context, pod string) ([]byte, error) {
	limit := int64(8 << 10)
	return t.client.Client().CoreV1().Pods(t.namespace).
		GetLogs(pod, &corev1.PodLogOptions{LimitBytes: &limit}).Do(ctx).Raw()
}
