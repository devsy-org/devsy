package dependencies

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheEffectGuardRejectsNonConstantFlags(t *testing.T) {
	for name, declaration := range map[string]string{
		"variable":          "var flags = os.O_RDONLY",
		"mismatched values": "const flags = os.O_RDONLY, os.O_RDONLY",
	} {
		t.Run(name, func(t *testing.T) {
			source := "import \"os\"\n" + declaration + "\nvar _, _ = os.OpenFile(\"x\", flags, 0)"
			require.Contains(t, guardViolations(t, snippetFile, source), outsideFlags)
		})
	}
}
