package batch

import (
	"context"
	"io"
)

const (
	SnapshotScript = snapshotScript
	DirPerm        = dirPerm
	FilePerm       = filePerm
	MaxPatchBytes  = maxPatchBytes
	MinSecretBytes = minSecretBytes
)

type GitCall struct {
	Dir    string
	Env    []string
	Stdout io.Writer
}

func Git(ctx context.Context, call GitCall, args ...string) error {
	return hostGit{}.run(ctx, gitCall{dir: call.Dir, env: call.Env, stdout: call.Stdout}, args...)
}

func GitOutput(ctx context.Context, call GitCall, args ...string) (string, error) {
	return hostGit{}.output(ctx, gitCall{dir: call.Dir, env: call.Env}, args...)
}

func DiffScript(before, after string) string {
	return diffScript(before, after)
}

func RenderScript(body string, env []string, shebang bool) (string, error) {
	return userScript{body: body, env: env, shebang: shebang}.render()
}

func IsObject(value string) bool {
	return objectRegex.MatchString(value)
}

func ValidEnvName(name string) bool {
	return envNameRegex.MatchString(name)
}

func PassedEnv(names []string) ([]string, error) {
	return passedEnv(names)
}

type MaskedWriter = maskedWriter

func NewMaskedWriter(out io.Writer, env []string) *MaskedWriter {
	return newMaskedWriter(out, env)
}

type LimitedBuffer = limitedBuffer

func NewLimitedBuffer(limit int) *LimitedBuffer {
	return &limitedBuffer{limit: limit}
}
