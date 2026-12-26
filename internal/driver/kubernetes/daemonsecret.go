package kubernetes

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/pkg/log"
	k8sv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const DaemonConfigKey = "daemon_config"

func (k *KubernetesDriver) EnsureDaemonConfigSecret(
	ctx context.Context,
	secretName string,
	data string,
) error {
	log.Debugf("Ensure daemon config secret")

	needCreate, err := k.recreateSecretIfNeeded(
		ctx,
		secretName,
		"Daemon config secret",
		func() bool { return k.shouldRecreateDaemonConfigSecret(ctx, data, secretName) },
	)
	if err != nil || !needCreate {
		return err
	}

	_, err = k.client.Client().CoreV1().Secrets(k.namespace).Create(ctx, &k8sv1.Secret{
		Name: secretName,
		Type: k8sv1.SecretTypeOpaque,
		Data: map[string][]byte{DaemonConfigKey: []byte(data)},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create daemon config secret: %w", err)
	}

	log.Debugf("Daemon config secret %q created", secretName)
	return nil
}

func (k *KubernetesDriver) DeleteDaemonConfigSecret(
	ctx context.Context,
	secretName string,
) error {
	return k.deleteSecret(ctx, secretName, "delete daemon config secret")
}

func (k *KubernetesDriver) shouldRecreateDaemonConfigSecret(
	ctx context.Context,
	newData string,
	secretName string,
) bool {
	secret, err := k.client.Client().
		CoreV1().
		Secrets(k.namespace).
		Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		return true
	}

	daemonConfigBytes, ok := secret.Data[DaemonConfigKey]
	if !ok {
		return true
	}

	return string(daemonConfigBytes) != newData
}
