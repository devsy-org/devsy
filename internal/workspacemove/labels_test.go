package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCarriedLabelsDropEarlierMoves(t *testing.T) {
	labels := map[string]string{
		"dev.containers.id": "abc",
		LabelMoveID:         "earlier-move",
		LabelMoveHelper:     "earlier-move",
		"app":               "notes",
	}
	assert.Equal(t, []string{"app", "dev.containers.id"}, carriedLabels(labels))
}
