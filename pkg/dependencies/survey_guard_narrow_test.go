package dependencies

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	outsideFlags = "opens a file with flags outside the reviewed set"
	outsideFile  = " outside its reviewed file"
)

func TestTheEffectGuardNarrowsReaderAndOpenHelpers(t *testing.T) {
	open := func(flags string) string {
		return "import \"os\"\nvar _, _ = os.OpenFile(\"x\", " + flags + ", 0)"
	}
	for name, test := range map[string]struct{ source, want string }{
		"reflect value": {"import \"reflect\"\nvar _ = reflect.ValueOf", "uses reflect.ValueOf"},
		"method by name": {
			"import \"reflect\"\nfunc f(t reflect.Type) { t.MethodByName(\"x\") }",
			"calls method MethodByName",
		},
		"method call": {
			"import \"reflect\"\nfunc f(t reflect.Type) { t.Method(0) }", "calls method Method",
		},
		"read all": {"import \"io\"\nvar _ = io.ReadAll", "uses io.ReadAll"},
		"copy":     {"import \"io\"\nvar _ = io.Copy", "uses io.Copy"},
		"scan":     {"import \"fmt\"\nvar _ = fmt.Fscan", "uses fmt.Fscan"},
		"decoder": {
			"import \"encoding/json\"\nvar _ = json.NewDecoder",
			"uses encoding/json.NewDecoder" + outsideFile,
		},
		"reader": {
			"import \"bytes\"\nvar _ = bytes.NewReader", "uses bytes.NewReader" + outsideFile,
		},
		"write flags":    {open("os.O_RDONLY|os.O_WRONLY"), outsideFlags},
		"truncate flags": {open("os.O_TRUNC"), outsideFlags},
		"computed flags": {
			"import \"os\"\nfunc f(flag int) { _, _ = os.OpenFile(\"x\", flag, 0) }", outsideFlags,
		},
		"added flags": {
			"import \"os\"\nfunc f(flag int) { _, _ = os.OpenFile(\"x\", os.O_RDONLY+flag, 0) }",
			outsideFlags,
		},
		"flags constant": {
			"import \"os\"\nconst flags = os.O_RDONLY | os.O_APPEND\n" +
				"var _, _ = os.OpenFile(\"x\", flags, 0)",
			outsideFlags,
		},
		"summed flags": {
			"import \"os\"\nimport \"syscall\"\nvar _, _ = os.OpenFile(\"x\", syscall.O_NOCTTY+syscall.O_NOCTTY, 0)",
			outsideFlags,
		},
		"missing mode": {"import \"os\"\nvar _, _ = os.OpenFile(\"x\", os.O_RDONLY)", outsideFlags},
		"function value": {
			"import \"os\"\nvar open = os.OpenFile", "uses os.OpenFile other than as a call",
		},
		"os open": {"import \"os\"\nvar _ = os.Open", "uses os.Open"},
	} {
		file, err := parser.ParseFile(
			token.NewFileSet(), "snippet.go", "package snippet\n"+test.source, parser.ParseComments,
		)
		require.NoError(t, err, name)

		require.Contains(
			t,
			strings.Join(effectViolations("snippet.go", file), "\n"),
			test.want,
			name,
		)
	}
}
