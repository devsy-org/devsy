package pool

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type pushedDocker struct {
	digests string
	ran     []string
}

func (d *pushedDocker) Output(context.Context, ...string) ([]byte, error) {
	return []byte(d.digests), nil
}

func (d *pushedDocker) Stream(_ context.Context, args ...string) error {
	d.ran = append(d.ran, strings.Join(args, " "))
	return nil
}

func TestPublisherReturnsTheDigestOfItsOwnRepository(t *testing.T) {
	docker := &pushedDocker{digests: "other/p@sha256:1\nreg/p@sha256:2\n"}
	images := publisher{docker: docker, repository: "reg/p"}
	got, err := images.push(t.Context(), "sha256:0123456789abcdef", "proxy")
	require.NoError(t, err)
	require.Equal(t, "reg/p@sha256:2", got)
	require.Equal(t, []string{
		"tag sha256:0123456789abcdef reg/p:proxy-0123456789ab",
		"push reg/p:proxy-0123456789ab",
	}, docker.ran)
}

func TestBuildAndPushRefusesATaggedDigest(t *testing.T) {
	err := buildAndPush(t.Context(), buildOptions{push: "reg/p@sha256:1"}, nil, nil)
	require.ErrorContains(t, err, "--push")
}
