package netstat

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListeningPorts(t *testing.T) {
	table := "  sl  local_address rem_address   st\n" +
		"   0: 00000000:0BB8 00000000:0000 0A 0:0 0:0 0 0 0 1 1 0\n" +
		"   1: 0100007F:1F90 00000000:0000 0A 0:0 0:0 0 0 0 2 1 0\n" +
		"   2: 0100007F:0BB9 0100007F:1F90 01 0:0 0:0 0 0 0 3 1 0\n" +
		"   3: 00000000:0016 00000000:0000 0A 0:0 0:0 0 0 0 4 1 0\n" +
		"  sl  local_address                         remote_address\n" +
		"   0: 00000000000000000000000000000000:0BB8 " +
		"00000000000000000000000000000000:0000 0A 0:0 0:0 0 0 0 5 1 0\n"
	assert.Equal(t, []int{3000, 8080}, ListeningPorts([]byte(table)))
}
