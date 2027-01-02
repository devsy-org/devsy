package imagepolicy

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheck(t *testing.T) {
	policy, err := Parse([]string{
		"ghcr.io/acme/**", "mcr.microsoft.com/devcontainers/*", "alpine:3.20",
		"localhost:5000/team/app",
	})
	require.NoError(t, err)

	for _, image := range []string{
		"ghcr.io/acme/base", "ghcr.io/acme/nested/base:1", "alpine:3.20",
		"docker.io/library/alpine:3.20", "index.docker.io/library/alpine:3.20",
		"mcr.microsoft.com/devcontainers/base:alpine", "localhost:5000/team/app:v1",
	} {
		require.NoError(t, policy.Check(image), image)
	}
	for _, image := range []string{
		"ghcr.io/acme", "ghcr.io/acme-evil/base", "ghcr.io.evil.example/acme/base",
		"evil.example/ghcr.io/acme/base", "alpine", "alpine:3.21", "ubuntu",
		"mcr.microsoft.com/devcontainers/a/b", "Alpine:3.20", "", "${BASE}",
	} {
		require.ErrorIs(t, policy.Check(image), ErrNotAllowed, image)
	}
	require.NoError(t, policy.CheckRepository("ghcr.io/acme/prebuilds"))
	require.Error(t, policy.CheckRepository("alpine"))
	require.NoError(t, Policy(nil).Check("anything"))
}

func TestParseRejectsWhatIsNotAPath(t *testing.T) {
	for _, value := range []string{"", "https://ghcr.io/acme", "ghcr.io/acme/", "a b"} {
		_, err := Parse([]string{value})
		require.Error(t, err, value)
	}
}

func TestDockerfile(t *testing.T) {
	policy, err := Parse([]string{"ghcr.io/acme/**"})
	require.NoError(t, err)

	allowed := []string{
		"FROM ghcr.io/acme/base",
		"# syntax=docker/dockerfile:1.7\nFROM ghcr.io/acme/base",
		"ARG BASE=ghcr.io/acme/base\nFROM ${BASE} AS build\nFROM scratch\nCOPY --from=build /a /a",
		"FROM ghcr.io/acme/a AS one\nFROM ONE\nCOPY --from=0 /a /a",
		"FROM ghcr.io/acme/a AS one\nFROM ghcr.io/acme/b\nRUN --mount=from=one,target=/x true",
	}
	for _, content := range allowed {
		require.NoError(t, policy.Dockerfile([]byte(content), nil), content)
	}
	refused := []string{
		"FROM ubuntu",
		"FROM ubuntu AS one\nFROM ghcr.io/acme/base",
		"FROM ghcr.io/acme/base\nCOPY --from=ubuntu /a /a",
		"FROM ghcr.io/acme/base\nRUN --mount=type=bind,from=ubuntu,target=/x true",
		"FROM ghcr.io/acme/base\nONBUILD COPY --from=ubuntu /a /a",
		"# syntax=evil.example/frontend\nFROM ghcr.io/acme/base",
		"FROM later\nFROM ghcr.io/acme/base AS later",
		"ARG BASE\nFROM ${BASE}",
		"FROM ghcr.io/acme/base:${TAG}",
		"FROM ghcr.io/acme/base\nFROM ${UNSET}",
		"ARG B=ghcr.io/acme/base\nARG B=ubuntu\nFROM $B",
	}
	for _, content := range refused {
		require.ErrorIs(t, policy.Dockerfile([]byte(content), nil), ErrNotAllowed, content)
	}
	args := map[string]string{"BASE": "ubuntu"}
	require.Error(t, policy.Dockerfile([]byte("ARG BASE=ghcr.io/acme/base\nFROM $BASE"), args))
	require.Error(t, policy.Dockerfile(
		[]byte("FROM ghcr.io/acme/base"), map[string]string{"BUILDKIT_SYNTAX": "x"}))
}
