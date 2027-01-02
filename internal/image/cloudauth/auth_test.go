package cloudauth

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetPodMetadataReadsASignedToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, privateClaims{
		Kubernetes: kubernetesClaim{Namespace: "team", Svcacct: ref{Name: "builder"}},
	}).SignedString(key)
	require.NoError(t, err)

	metadata, err := getPodMetadata([]byte(token + "\n"))

	require.NoError(t, err)
	assert.Equal(t, podMetadata{namespace: "team", serviceAccountName: "builder"}, metadata)
}

func TestGetPodMetadataRefusesAnIncompleteToken(t *testing.T) {
	_, err := getPodMetadata([]byte("not-a-token"))

	assert.Error(t, err)
}
