package dockerfile

import (
	_ "embed"
	"strings"
	"testing"

	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/stretchr/testify/suite"
)

const (
	baseVersion = "BASE_VERSION"
)

const (
	testBaseImageArg = "BASE_IMAGE"
)

//go:embed testdata/Dockerfile
var testDockerFileContents string

type ParseTestSuite struct {
	suite.Suite
}

func TestParseTestSuite(t *testing.T) {
	suite.Run(t, new(ParseTestSuite))
}

func (s *ParseTestSuite) TestBuildContextFiles() {
	dockerFile, err := Parse(testDockerFileContents)
	s.NoError(err)

	files := dockerFile.BuildContextFiles()
	s.Equal(2, len(files))
	s.Equal("app", files[0])
	s.Equal("files", files[1])
}

func (s *ParseTestSuite) TestBuildContextFilesPreservesAddAndCopyOrder() {
	const sourceFile = "source.txt"
	dockerFile, err := Parse(`FROM alpine AS build
ADD archive.tar config.json /build/
RUN echo done
FROM alpine
COPY source.txt other.txt /app/
COPY --from=build /build/tool /usr/local/bin/
COPY source.txt source.txt /copies/
ADD assets /app/assets`)
	s.Require().NoError(err)
	dockerFile.Stages[0].Instructions = append(dockerFile.Stages[0].Instructions,
		&parser.Node{Value: "INVALID"})

	s.Equal([]string{
		"archive.tar", "config.json", sourceFile, "other.txt",
		sourceFile, sourceFile, "assets",
	},
		dockerFile.BuildContextFiles())
}

func (s *ParseTestSuite) TestBuildContextFilesCoversEveryContextRead() {
	cases := map[string][]string{
		"RUN echo hi": {},
		"RUN --mount=type=cache,target=/c echo hi":           {},
		"RUN --mount=type=bind,from=other,target=/o echo hi": {},
		"RUN --mount=type=bind,source=./go.mod,target=/m ls": {"go.mod"},
		"RUN --mount=target=/src make":                       {"."},
		"COPY . /app":                                        {"."},
		"COPY ./src/ /app/":                                  {"src"},
		"COPY ${DIR}/x /app":                                 {"."},
		"COPY src/**/*.go /app/":                             {"."},
		"ADD https://example.com/a.tar /a":                   {},
		"ADD git@github.com:devsy-org/devsy.git /a":          {},
		"ADD git@local.txt /a":                               {"git@local.txt"},
		"ADD user@host:org/project.git /a":                   {},
		"COPY --from=build /out /out\nCOPY pack*.json ./":    {"pack*.json"},
	}
	for instruction, expected := range cases {
		parsed, err := Parse("FROM alpine\n" + strings.ReplaceAll(instruction, "\\n", "\n"))
		s.Require().NoError(err, instruction)
		s.Equal(expected, parsed.BuildContextFiles(), instruction)
	}
}

func (s *ParseTestSuite) TestQuotedBuildContextFiles() {
	parsed, err := Parse(`FROM alpine
COPY "package.json" './source'/file /app/
ADD 'assets/*.txt' /assets/
COPY ["two words.txt", "/app/"]
COPY --from=build "generated" /app/
ADD 'git@github.com:devsy-org/devsy.git' /repo/
COPY "${DIR}/input" /app/
COPY "unfinished /app/`)
	s.Require().NoError(err)
	s.Equal([]string{
		"package.json", "source/file", "assets/*.txt", "two words.txt", ".", ".",
	}, parsed.BuildContextFiles())
}

func (s *ParseTestSuite) TestBuildContextFileEscapeDirective() {
	parsed, err := Parse("# escape=`\nFROM alpine\nCOPY `\"file`\" /app/")
	s.Require().NoError(err)
	s.Equal([]string{`"file"`}, parsed.BuildContextFiles())
}

func (s *ParseTestSuite) TestFindBaseImage() {
	dockerfile := `FROM ubuntu:20.04`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:20.04", baseImage)
}

func (s *ParseTestSuite) TestFindBaseImageWithArgs() {
	dockerfile := `ARG BASE_IMAGE=ubuntu
ARG BASE_VERSION=20.04
FROM ${BASE_IMAGE}:${BASE_VERSION}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:20.04", baseImage)

	baseImage = d.FindBaseImage(
		map[string]string{testBaseImageArg: "debian", baseVersion: "11"},
		"",
	)
	s.Equal("debian:11", baseImage)
}

func (s *ParseTestSuite) TestFindBaseImageWithArgsNoDefaults() {
	dockerfile := `ARG BASE_IMAGE
ARG BASE_VERSION
FROM ${BASE_IMAGE}:${BASE_VERSION}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(
		map[string]string{testBaseImageArg: "alpine", baseVersion: "3.18"},
		"",
	)
	s.Equal("alpine:3.18", baseImage)

	baseImage = d.FindBaseImage(map[string]string{}, "")
	s.Equal(":", baseImage)
}

func (s *ParseTestSuite) TestFindBaseImageMultistage() {
	dockerfile := `FROM ubuntu AS base
RUN apt update
FROM base
RUN mkdir /app`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu", baseImage)
}

func (s *ParseTestSuite) TestFindBaseImageMultistageWithArgs() {
	dockerfile := `ARG BASE_IMAGE=golang
ARG BASE_VERSION=1.21
FROM ${BASE_IMAGE}:${BASE_VERSION} AS builder
RUN go build

FROM ${BASE_IMAGE}:${BASE_VERSION}
COPY --from=builder /app /app`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("golang:1.21", baseImage)

	baseImage = d.FindBaseImage(map[string]string{}, "builder")
	s.Equal("golang:1.21", baseImage)

	baseImage = d.FindBaseImage(
		map[string]string{testBaseImageArg: "node", baseVersion: "18"},
		"",
	)
	s.Equal("node:18", baseImage)
}

func (s *ParseTestSuite) TestFindUserStatement() {
	dockerfile := `FROM ubuntu
USER testuser`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{}, map[string]string{}, "")
	s.Equal("testuser", user)
}

func (s *ParseTestSuite) TestFindUserStatementWithVariable() {
	dockerfile := `FROM ubuntu
ARG USERNAME=defaultuser
USER $USERNAME`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{"USERNAME": "myuser"}, map[string]string{}, "")
	s.Equal("myuser", user)
}

func (s *ParseTestSuite) TestEnsureFinalStageName() {
	dockerfile := `FROM ubuntu
RUN echo hello`

	stageName, modifiedDockerfile, err := EnsureFinalStageName(dockerfile, "final")
	s.NoError(err)
	s.Equal("final", stageName)
	s.Contains(modifiedDockerfile, "AS final")
}

func (s *ParseTestSuite) TestEnsureFinalStageNameExisting() {
	dockerfile := `FROM ubuntu AS existing
RUN echo hello`

	stageName, modifiedDockerfile, err := EnsureFinalStageName(dockerfile, "final")
	s.NoError(err)
	s.Equal("existing", stageName)
	s.Equal("", modifiedDockerfile)
}

func (s *ParseTestSuite) TestRemoveSyntaxVersion() {
	dockerfile := `# syntax=docker/dockerfile:1.4
FROM ubuntu
RUN echo hello`

	result := RemoveSyntaxVersion(dockerfile)
	s.NotContains(result, "syntax=")
	s.Contains(result, "FROM ubuntu")
}

func (s *ParseTestSuite) TestParseErrors() {
	dockerfile := `RUN echo hello`
	d, err := Parse(dockerfile)
	s.NoError(err)
	s.Empty(d.Stages)

	_, err = Parse("")
	s.Error(err)
	s.Contains(err.Error(), "file with no instructions")
}

func (s *ParseTestSuite) TestVariableReplacement() {
	dockerfile := `FROM ubuntu
ARG USERNAME=defaultuser
ENV USER_HOME=/home/${USERNAME}
USER ${USERNAME:-root}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{"USERNAME": "testuser"}, map[string]string{}, "")
	s.Equal("testuser", user)

	user = d.FindUserStatement(map[string]string{}, map[string]string{}, "")
	s.Equal("defaultuser", user)
}

func (s *ParseTestSuite) TestMultistageUserResolution() {
	dockerfile := `FROM ubuntu AS base
USER baseuser

FROM base AS final
USER finaluser`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{}, map[string]string{}, "base")
	s.Equal("baseuser", user)

	user = d.FindUserStatement(map[string]string{}, map[string]string{}, "final")
	s.Equal("finaluser", user)
}

func (s *ParseTestSuite) TestEnsureDockerfileErrors() {
	_, _, err := EnsureFinalStageName("RUN echo hello", "final")
	s.Error(err)
	s.Contains(err.Error(), "no FROM statement")

	_, _, err = EnsureFinalStageName("FROM", "final")
	s.Error(err)
	s.Contains(err.Error(), "cannot parse FROM statement")
}

func (s *ParseTestSuite) TestCircularStageReference() {
	dockerfile := `FROM stage2 AS stage1
FROM stage1 AS stage2`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{}, map[string]string{}, "stage1")
	s.Equal("", user)
}

func (s *ParseTestSuite) TestFindBaseImageCircularReference() {
	dockerfile := `FROM stage2 AS stage1
FROM stage1 AS stage2`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "stage1")
	s.Equal("", baseImage, "circular stage reference must not recurse endlessly")
}

func (s *ParseTestSuite) TestBaseImageEnvironmentVariables() {
	dockerfile := `FROM ubuntu
USER $USER`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{}, map[string]string{"USER": "baseuser"}, "")
	s.Equal("baseuser", user)
}

func (s *ParseTestSuite) TestEmptyUserStatement() {
	dockerfile := `FROM ubuntu`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(map[string]string{}, map[string]string{}, "")
	s.Equal("", user)
}

func (s *ParseTestSuite) TestComplexMultistageScenario() {
	dockerfile := `FROM ubuntu AS base
ARG BASE_USER=baseuser
USER $BASE_USER

FROM base AS middle
ENV MIDDLE_USER=middleuser
USER $MIDDLE_USER

FROM middle
ARG FINAL_USER=finaluser
USER $FINAL_USER`
	d, err := Parse(dockerfile)
	s.NoError(err)

	user := d.FindUserStatement(
		map[string]string{"FINAL_USER": "testfinal"},
		map[string]string{},
		"",
	)
	s.Equal("testfinal", user)

	user = d.FindUserStatement(map[string]string{}, map[string]string{}, "middle")
	s.Equal("middleuser", user)

	user = d.FindUserStatement(
		map[string]string{"BASE_USER": "testbase"},
		map[string]string{},
		"base",
	)
	s.Equal("testbase", user)
}

func (s *ParseTestSuite) TestArgScopeAcrossStages() {
	dockerfile := `ARG GLOBAL_ARG=global
FROM ubuntu AS stage1
ARG STAGE_ARG=stage1val
RUN echo $GLOBAL_ARG

FROM ubuntu AS stage2
RUN echo $STAGE_ARG`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "stage1")
	s.Equal("ubuntu", baseImage)

	baseImage = d.FindBaseImage(map[string]string{}, "stage2")
	s.Equal("ubuntu", baseImage)
}

func (s *ParseTestSuite) TestArgRedeclarationAfterFrom() {
	dockerfile := `ARG VERSION=1.0
FROM ubuntu:${VERSION}
ARG VERSION
RUN echo ${VERSION}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:1.0", baseImage)

	baseImage = d.FindBaseImage(map[string]string{"VERSION": "2.0"}, "")
	s.Equal("ubuntu:2.0", baseImage)
}

func (s *ParseTestSuite) TestArgNotAvailableAfterFromWithoutRedeclaration() {
	dockerfile := `ARG VERSION=1.0
FROM ubuntu:${VERSION}
USER ${VERSION}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:1.0", baseImage)

	user := d.FindUserStatement(map[string]string{}, map[string]string{}, "")
	s.Equal("", user)
}

func (s *ParseTestSuite) TestArgEmptyBuildArgOverridesDefault() {
	dockerfile := `ARG IMAGE_TAG=latest
FROM alpine:${IMAGE_TAG}`
	d, err := Parse(dockerfile)
	s.Require().NoError(err)

	baseImage := d.FindBaseImage(map[string]string{"IMAGE_TAG": ""}, "")
	s.Equal("alpine:", baseImage)
}

func (s *ParseTestSuite) TestArgEmptyValue() {
	dockerfile := `ARG EMPTY_ARG=
FROM ubuntu:${EMPTY_ARG}latest`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:latest", baseImage)
}

func (s *ParseTestSuite) TestArgOverriding() {
	dockerfile := `ARG VERSION=1.0
ARG VERSION=2.0
FROM ubuntu:${VERSION}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(map[string]string{}, "")
	s.Equal("ubuntu:2.0", baseImage)
}

func (s *ParseTestSuite) TestMultipleArgsInSingleExpression() {
	dockerfile := `ARG REGISTRY=docker.io
ARG IMAGE=library/ubuntu
ARG TAG=20.04
FROM ${REGISTRY}/${IMAGE}:${TAG}`
	d, err := Parse(dockerfile)
	s.NoError(err)

	baseImage := d.FindBaseImage(
		map[string]string{"REGISTRY": "gcr.io", "IMAGE": "my/image", "TAG": "latest"},
		"",
	)
	s.Equal("gcr.io/my/image:latest", baseImage)
}

func (s *ParseTestSuite) TestValuelessUserDoesNotPanic() {
	d, err := Parse("FROM ubuntu\nUSER")
	s.NoError(err)
	s.Require().NotEmpty(d.Stages)
	s.Empty(d.Stages[0].Users[0].Key)
}

func (s *ParseTestSuite) TestValuelessArgDoesNotPanic() {
	d, err := Parse("FROM ubuntu\nARG")
	s.NoError(err)
	s.Require().NotEmpty(d.Stages)
	s.Empty(d.Stages[0].Args[0].Key)
}
