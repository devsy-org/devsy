package dependencies

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestZZOpenMatrix(t *testing.T) {
	buffer := make([]uint16, 1024)
	name, _ := windows.UTF16PtrFromString("C:")
	_, qerr := windows.QueryDosDevice(name, &buffer[0], 1024)
	target := windows.UTF16ToString(buffer)
	t.Errorf("DIAG target=%q err=%v", target, qerr)
	names := []string{target + "\\", target, "\\??\\C:\\"}
	options := map[string]uint32{
		"full":        windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_DIRECTORY_FILE,
		"noRecall":    windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_DIRECTORY_FILE,
		"noReparse":   windows.FILE_OPEN_NO_RECALL | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_DIRECTORY_FILE,
		"noSync":      windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL | windows.FILE_DIRECTORY_FILE,
		"noDirectory": windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL | windows.FILE_SYNCHRONOUS_IO_NONALERT,
		"dirOnly":     windows.FILE_DIRECTORY_FILE,
		"none":        0,
	}
	for _, objectName := range names {
		for label, option := range options {
			for _, access := range []uint32{
				windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE, windows.FILE_READ_ATTRIBUTES,
			} {
				err := tryOpen(objectName, option, access)
				t.Errorf("DIAG name=%q opt=%s access=%#x -> %v", objectName, label, access, err)
			}
		}
	}
}

func tryOpen(objectName string, options, access uint32) error {
	unicode, err := windows.NewNTUnicodeString(objectName)
	if err != nil {
		return err
	}
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: unicode, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access, &attributes, &windows.IO_STATUS_BLOCK{}, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, options, 0, 0)
	if err == nil {
		_ = windows.CloseHandle(handle)
	}
	return err
}
