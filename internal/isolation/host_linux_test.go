package isolation

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKVMProblem(t *testing.T) {
	assert.Contains(t, kvmProblem(fs.ErrPermission, "amd64", nil), "usermod -aG kvm")
	assert.Contains(t,
		kvmProblem(fs.ErrNotExist, "amd64", []byte("flags\t: fpu sse2\n")),
		"nested virtualization")
	assert.Contains(t,
		kvmProblem(fs.ErrNotExist, "amd64", []byte("flags\t: fpu vmx sse2\n")),
		"load the kvm kernel module")
	assert.Contains(t, kvmProblem(fs.ErrNotExist, "arm64", []byte("Features: fp\n")), "kvm")
}
