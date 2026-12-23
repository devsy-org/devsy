package agentcontainer_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContainerAgentStaysFreeOfHostOnlyLibraries(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	require.NoError(t, err)

	for dependency := range strings.FieldsSeq(string(out)) {
		for _, banned := range []string{
			"github.com/aws/",
			"github.com/awslabs/",
			"github.com/getsops/",
			"google.golang.org/api/",
			"k8s.io/client-go/kubernetes",
			"k8s.io/client-go/rest",
			"k8s.io/client-go/tools/clientcmd",
		} {
			assert.False(
				t,
				strings.HasPrefix(dependency, banned),
				"%s must not be linked",
				dependency,
			)
		}
	}
}
