//go:build windows

package workspace

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestZZWindowsInspectionDiag(t *testing.T) {
	root := physicalTempDir(t)
	name, _ := windows.UTF16PtrFromString(root[:2])
	buffer := make([]uint16, 1024)
	_, err := windows.QueryDosDevice(name, &buffer[0], 1024)
	target := windows.UTF16ToString(buffer)
	t.Errorf("DIAG root=%q target=%q err=%v", root, target, err)
	for _, request := range []struct {
		name string
		dir  bool
	}{{target + "\\", true}} {
		objectName, convErr := windows.NewNTUnicodeString(request.name)
		attributes := windows.OBJECT_ATTRIBUTES{ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE}
		attributes.Length = uint32(unsafeSizeofAttributes(&attributes))
		var handle windows.Handle
		options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL |
			windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_DIRECTORY_FILE)
		openErr := windows.NtCreateFile(&handle, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
			&attributes, &windows.IO_STATUS_BLOCK{}, nil, 0,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			windows.FILE_OPEN, options, 0, 0)
		t.Errorf("DIAG open %q conv=%v err=%T %v", request.name, convErr, openErr, openErr)
		if openErr == nil {
			_ = windows.CloseHandle(handle)
		}
	}
}
