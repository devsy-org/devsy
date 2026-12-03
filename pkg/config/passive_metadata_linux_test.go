package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPassiveMetadataMountTablePolicy(t *testing.T) {
	table := []byte("1 0 1:1 / / rw - ext4 fixture rw\n" +
		"2 1 1:2 / /tmp rw - tmpfs fixture rw\n" +
		"3 1 1:3 / /mnt/shared\\040folder rw - nfs fixture rw\n" +
		"4 1 1:4 / /mnt/auto rw - autofs fixture rw\n" +
		"5 1 1:5 / /mnt/overlay rw - overlay fixture rw\n")
	require.True(t, reviewedMountPath(table, "/tmp/saved/metadata"))
	require.True(t, reviewedMountPath(table, "/mnt/shared folder copy/metadata"))
	require.False(t, reviewedMountPath(table, "/mnt/shared folder/metadata"))
	require.False(t, reviewedMountPath(table, "/MNT/SHARED FOLDER/metadata"))
	require.False(t, reviewedMountPath(table, "/mnt/auto/metadata"))
	require.False(t, reviewedMountPath(table, "/mnt/overlay/metadata"))
	require.False(t, reviewedMountPath([]byte("incomplete"), "/tmp/saved/metadata"))
}
