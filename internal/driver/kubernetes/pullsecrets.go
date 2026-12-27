package kubernetes

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/dockercredentials"
	"github.com/devsy-org/devsy/pkg/log"
	k8sv1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (k *KubernetesDriver) EnsurePullSecret(
	ctx context.Context,
	pullSecretName string,
	dockerImage string,
) (bool, error) {
	log.Debugf("Ensure pull secrets")

	host, err := GetRegistryFromImageName(dockerImage)
	if err != nil {
		return false, fmt.Errorf("get registry from image name: %w", err)
	}

	dockerCredentials, err := dockercredentials.GetAuthConfig(host)
	if err != nil {
		return false, fmt.Errorf("retrieve credentials for %s: %w", host, err)
	}
	if !hasUsableCredentials(dockerCredentials) {
		log.Debugf("no credentials configured for registry %s; pulling anonymously", host)
		return false, nil
	}

	needCreate, err := k.prepareSecretRecreation(ctx, dockerCredentials, pullSecretName, host)
	if err != nil {
		return false, err
	}
	if !needCreate {
		return true, nil
	}

	err = k.createPullSecret(ctx, pullSecretName, dockerCredentials)
	if err != nil {
		return false, err
	}

	log.Debugf("Pull secret %q created", pullSecretName)
	return true, nil
}

func hasUsableCredentials(creds *dockercredentials.Credentials) bool {
	return creds != nil && creds.Username != "" && creds.Secret != ""
}

// prepareSecretRecreation deletes an existing pull secret if it is outdated and
// reports whether the secret still needs to be created.
func (k *KubernetesDriver) prepareSecretRecreation(
	ctx context.Context,
	dockerCredentials *dockercredentials.Credentials,
	pullSecretName, host string,
) (bool, error) {
	return k.recreateSecretIfNeeded(
		ctx,
		pullSecretName,
		"Pull secret",
		func() bool { return k.shouldRecreateSecret(ctx, dockerCredentials, pullSecretName, host) },
	)
}

func (k *KubernetesDriver) recreateSecretIfNeeded(
	ctx context.Context,
	secretName, label string,
	isOutdated func() bool,
) (bool, error) {
	if !k.secretExists(ctx, secretName) {
		return true, nil
	}

	if !isOutdated() {
		log.Debugf("%s %q already exists and is up to date", label, secretName)
		return false, nil
	}

	log.Debugf(
		"%s %q already exists, but is outdated. Recreating",
		label,
		secretName,
	)
	if err := k.DeleteSecret(ctx, secretName); err != nil {
		return false, err
	}

	return true, nil
}

func (k *KubernetesDriver) ReadSecretContents(
	ctx context.Context,
	pullSecretName string,
	host string,
) (string, error) {
	secret, err := k.client.Client().
		CoreV1().
		Secrets(k.namespace).
		Get(ctx, pullSecretName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("get secret: %w", err)
	}

	return DecodeAuthTokenFromPullSecret(secret, host)
}

func (k *KubernetesDriver) DeleteSecret(
	ctx context.Context,
	secretName string,
) error {
	return k.deleteSecret(ctx, secretName, "delete secret")
}

func (k *KubernetesDriver) deleteSecret(
	ctx context.Context,
	secretName, errPrefix string,
) error {
	if !k.secretExists(ctx, secretName) {
		return nil
	}

	err := k.client.Client().
		CoreV1().
		Secrets(k.namespace).
		Delete(ctx, secretName, metav1.DeleteOptions{})
	if err != nil && !kerrors.IsNotFound(err) {
		return fmt.Errorf("%s: %w", errPrefix, err)
	}

	return nil
}

func (k *KubernetesDriver) shouldRecreateSecret(
	ctx context.Context,
	dockerCredentials *dockercredentials.Credentials,
	pullSecretName, host string,
) bool {
	existingAuthToken, err := k.ReadSecretContents(ctx, pullSecretName, host)
	if err != nil {
		return true
	}
	return existingAuthToken != dockerCredentials.AuthToken()
}

func (k *KubernetesDriver) secretExists(
	ctx context.Context,
	secretName string,
) bool {
	_, err := k.client.Client().
		CoreV1().
		Secrets(k.namespace).
		Get(ctx, secretName, metav1.GetOptions{})
	return err == nil
}

func (k *KubernetesDriver) createPullSecret(
	ctx context.Context,
	pullSecretName string,
	dockerCredentials *dockercredentials.Credentials,
) error {
	authToken := dockerCredentials.AuthToken()
	email := "dev@devsy.sh"

	encodedSecretData, err := PreparePullSecretData(dockerCredentials.ServerURL, authToken, email)
	if err != nil {
		return fmt.Errorf("prepare pull secret data: %w", err)
	}

	_, err = k.client.Client().CoreV1().Secrets(k.namespace).Create(ctx, &k8sv1.Secret{
		Name: pullSecretName,
		Type: k8sv1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			".dockerconfigjson": []byte(encodedSecretData),
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create pull secret: %w", err)
	}

	return nil
}
