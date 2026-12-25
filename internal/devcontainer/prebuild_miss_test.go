package devcontainer

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/stretchr/testify/assert"
)

func TestPrebuildMissReason(t *testing.T) {
	cases := []struct {
		err      error
		expected string
	}{
		{&transport.Error{StatusCode: http.StatusNotFound}, "no image with this tag"},
		{&transport.Error{StatusCode: http.StatusUnauthorized}, "docker login"},
		{&transport.Error{StatusCode: http.StatusForbidden}, "docker login"},
		{errors.New("no child with platform linux/arm64"), "no linux/arm64 variant"},
		{errors.New("connection refused"), "connection refused"},
	}
	for _, c := range cases {
		reason := prebuildMissReason(fmt.Errorf("retrieve image: %w", c.err), "arm64")
		assert.Contains(t, reason, c.expected)
	}
}
