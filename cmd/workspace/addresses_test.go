package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/stretchr/testify/assert"
)

func TestAnAddressIsSelectedLikeAnyWorkspaceArgument(t *testing.T) {
	const id = "my-app"
	want := []workspaceaddress.Address{{Workspace: id}}
	for _, selector := range []string{id, "My-App"} {
		addresses := []workspaceaddress.Address{{Workspace: id}, {Workspace: "other"}}
		assert.Equal(t, want, selectAddresses(addresses, selector), selector)
	}
}
