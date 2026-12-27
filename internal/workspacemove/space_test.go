package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpaceIsAddedUpPerFilesystem(t *testing.T) {
	disks := map[string]diskSpace{}

	require.NoError(t, addDisk(disks, "1048576 /dev/sda1", 400))
	require.NoError(t, addDisk(disks, "1048572 /dev/sda1", 500))
	require.NoError(t, addDisk(disks, "1048576 /dev/sdb1", 7))
	require.Error(t, addDisk(disks, "none", 1))

	assert.Equal(t, diskSpace{avail: 1048572, needed: 900}, disks["/dev/sda1"])
	assert.Equal(t, diskSpace{avail: 1048576, needed: 7}, disks["/dev/sdb1"])
}
