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
	one, two := strings.Repeat("1", 64), strings.Repeat("2", 64)
	docker := &pushedDocker{digests: "other/p@sha256:" + one + "\nreg.io/p@sha256:" + two + "\n"}
	images := publisher{docker: docker, repository: "reg.io/p"}
	got, err := images.push(t.Context(), "sha256:0123456789abcdef", "proxy")
	require.NoError(t, err)
	require.Equal(t, "reg.io/p@sha256:"+two, got)
	require.Equal(t, []string{
		"tag sha256:0123456789abcdef reg.io/p:proxy-0123456789ab",
		"push reg.io/p:proxy-0123456789ab",
	}, docker.ran)
}

func TestPublisherMatchesDockerHubShortNames(t *testing.T) {
	images := publisher{
		docker:     &pushedDocker{digests: "team/p@sha256:" + strings.Repeat("a", 64) + "\n"},
		repository: "docker.io/team/p",
	}
	got, err := images.push(t.Context(), "sha256:0123456789abcdef", "proxy")
	require.NoError(t, err)
	require.Equal(t, "team/p@sha256:"+strings.Repeat("a", 64), got)
}

func TestBuildAndPushRefusesATaggedDigest(t *testing.T) {
	err := buildAndPush(t.Context(), buildOptions{push: "reg/p@sha256:1"}, nil, nil)
	require.ErrorContains(t, err, "--push")
}
