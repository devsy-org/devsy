package dependencies

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// Imports that could start a program, reach a network, or load code. The
// repository packages are listed because lookup must stay below them.
var forbiddenEffectImports = []string{
	"os/exec", "net", "plugin", "C", "golang.org/x/crypto/ssh", "golang.org/x/sys/unix",
	"github.com/devsy-org/devsy/pkg/workspace", "github.com/devsy-org/devsy/pkg/driver",
	"github.com/devsy-org/devsy/pkg/provider", "github.com/devsy-org/devsy/pkg/config",
	"github.com/devsy-org/devsy/cmd",
}

// Calls that start a process, make a raw system call, or read file content.
// They are keyed by import path, so an alias cannot hide them.
var forbiddenEffectCalls = map[string][]string{
	"os": {"StartProcess", "FindProcess", "ReadFile", "ReadDir", "Open"},
	"syscall": {
		"Exec", "ForkExec", "StartProcess", "CreateProcess",
		"Syscall", "Syscall6", "Syscall9", "RawSyscall", "RawSyscall6", "SyscallN",
	},
	"golang.org/x/sys/windows": {"CreateProcess", "CreateProcessAsUser", "ShellExecute"},
}

// The whole package observes files only. This is a lexical guard on direct
// imports and calls: it cannot see a dependency's own behavior, which the
// reviewed list of dependencies and the inspector code cover. A reviewer reading
// the lists can see what would have to change before a survey could start a
// program or dial.
func TestPackageNeverStartsAProgramOrDialsANetwork(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
		require.NoError(t, err)
		requireNoEffectImports(t, name, file)
		requireNoEffectCalls(t, name, file)
		requireNoLinkname(t, name, file)
	}
	require.Greater(t, checked, 10)
}

func requireNoEffectImports(t *testing.T, name string, file *ast.File) {
	t.Helper()
	for _, imported := range file.Imports {
		importPath, err := strconv.Unquote(imported.Path.Value)
		require.NoError(t, err)
		require.False(t, imported.Name != nil && imported.Name.Name == ".",
			"%s dot-imports %s", name, importPath)
		for _, forbidden := range forbiddenEffectImports {
			require.False(
				t,
				importPath == forbidden || strings.HasPrefix(importPath, forbidden+"/"),
				"%s imports %s",
				name,
				importPath,
			)
		}
	}
}

func requireNoEffectCalls(t *testing.T, name string, file *ast.File) {
	t.Helper()
	paths := importPathsByName(t, file)
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := selector.X.(*ast.Ident); ok {
			require.False(
				t,
				slices.Contains(forbiddenEffectCalls[paths[pkg.Name]], selector.Sel.Name),
				"%s uses %s.%s",
				name,
				paths[pkg.Name],
				selector.Sel.Name,
			)
		}
		return true
	})
}

func importPathsByName(t *testing.T, file *ast.File) map[string]string {
	t.Helper()
	paths := make(map[string]string, len(file.Imports))
	for _, imported := range file.Imports {
		importPath, err := strconv.Unquote(imported.Path.Value)
		require.NoError(t, err)
		local := path.Base(importPath)
		if imported.Name != nil {
			local = imported.Name.Name
		}
		paths[local] = importPath
	}
	return paths
}

func requireNoLinkname(t *testing.T, name string, file *ast.File) {
	t.Helper()
	for _, group := range file.Comments {
		for _, comment := range group.List {
			require.NotContains(t, comment.Text, "go:linkname", name)
		}
	}
}

// Survey never reads these endpoint values, so this test only fails if code
// starts to dial a configured value. The import list above is the real guard
// against any network use.
func (s *surveySuite) TestEndpointOptionsNeverOpenAConnection() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	var accepted atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = connection.Close()
		}
	}()
	endpoint := "tcp://" + listener.Addr().String()
	path := s.executable("tools/docker")
	for _, provider := range []string{toolDocker, surveyTestPodman, surveyTestKubernetes} {
		request := s.request(provider, filepath.Dir(path))
		request.Options[surveyTestEndpointOption] = SurveyOption{
			Value: endpoint, UserProvided: true,
		}
		request.Options["KUBERNETES_CONFIG"] = SurveyOption{Value: listener.Addr().String()}
		request.Options["KUBECONFIG"] = SurveyOption{Value: endpoint}
		s.survey(request)
	}

	s.Require().NoError(listener.Close())
	<-done

	s.Zero(accepted.Load())
}
