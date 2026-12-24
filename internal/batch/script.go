package batch

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

const snapshotScript = `set -e
command -v git >/dev/null 2>&1 || { echo 'git is not installed in this workspace' >&2; exit 1; }
top=$(git -c safe.directory='*' rev-parse --show-toplevel)
cd "$top"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GIT_INDEX_FILE="$tmp/index"
git -c safe.directory='*' read-tree HEAD
git -c safe.directory='*' add -A
git -c safe.directory='*' write-tree
`

func diffScript(before, after string) string {
	return fmt.Sprintf(`set -e
cd "$(git -c safe.directory='*' rev-parse --show-toplevel)"
git -c safe.directory='*' diff --binary --full-index --no-renames --no-color \
  --no-ext-diff --no-textconv --src-prefix=a/ --dst-prefix=b/ %s %s
`, before, after)
}

type userScript struct {
	body    string
	env     []string
	shebang bool
}

func (s userScript) render() (string, error) {
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("prepare script: %w", err)
	}
	marker := "DEVSY_BATCH_" + hex.EncodeToString(random)
	var out strings.Builder
	for _, entry := range s.env {
		name, value, _ := strings.Cut(entry, "=")
		fmt.Fprintf(&out, "export %s=%s\n", name, shellQuote(value))
	}
	out.WriteString("f=$(mktemp) || exit 1\n")
	fmt.Fprintf(
		&out,
		"cat >\"$f\" <<'%s'\n%s\n%s\n",
		marker,
		strings.TrimRight(s.body, "\n"),
		marker,
	)
	out.WriteString("rc=0\n")
	if s.shebang && strings.HasPrefix(s.body, "#!") {
		out.WriteString("chmod +x \"$f\"\n\"$f\" </dev/null || rc=$?\n")
	} else {
		out.WriteString("sh -e \"$f\" </dev/null || rc=$?\n")
	}
	out.WriteString("rm -f \"$f\"\nexit $rc\n")
	return out.String(), nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func stringReader(value string) io.Reader {
	return strings.NewReader(value)
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("output is larger than %d bytes", b.limit)
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
