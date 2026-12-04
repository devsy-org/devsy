package config

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const passiveWindowsAccess = windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE

func openPassiveMetadata(root string, parts []string) (*os.File, error) {
	volume, err := passiveWindowsVolume(root)
	if err != nil {
		return nil, err
	}
	dir, err := openPassiveWindows(0, volume+`\`, passiveWindowsAccess, true)
	if err != nil {
		return nil, err
	}
	for _, name := range parts[:len(parts)-1] {
		next, err := openPassiveWindows(dir, name, passiveWindowsAccess, true)
		_ = windows.CloseHandle(dir)
		if err != nil {
			return nil, err
		}
		dir = next
	}
	defer func() { _ = windows.CloseHandle(dir) }()
	handle, err := openPassiveWindows(
		dir, parts[len(parts)-1], passiveWindowsAccess|windows.FILE_READ_DATA, false,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), "passive metadata"), nil
}

func passiveWindowsVolume(root string) (string, error) {
	if len(root) != 3 || root[1:] != `:\` {
		return "", errPassiveMetadata
	}
	drive, err := windows.UTF16PtrFromString(root[:2])
	if err != nil {
		return "", errPassiveMetadata
	}
	var buffer [1024]uint16
	if _, err := windows.QueryDosDevice(drive, &buffer[0], uint32(len(buffer))); err != nil {
		return "", errPassiveMetadata
	}
	volume := windows.UTF16ToString(buffer[:])
	number, found := strings.CutPrefix(volume, `\Device\HarddiskVolume`)
	if !found || number == "" || strings.Trim(number, "0123456789") != "" {
		return "", errPassiveMetadata
	}
	return volume, nil
}

func openPassiveWindows(
	parent windows.Handle, name string, access uint32, directory bool,
) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, errPassiveMetadata
	}
	object := windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent, ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	object.Length = uint32(unsafe.Sizeof(object))
	options := uint32(
		windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL | windows.FILE_SYNCHRONOUS_IO_NONALERT,
	)
	if !directory {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	var handle windows.Handle
	err = windows.NtCreateFile(
		&handle, access, &object, &windows.IO_STATUS_BLOCK{}, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, options, 0, 0,
	)
	if err != nil {
		return 0, passiveWindowsOpenError(err)
	}
	if !validPassiveWindowsHandle(handle, directory) {
		_ = windows.CloseHandle(handle)
		return 0, errPassiveMetadata
	}
	return handle, nil
}

func passiveWindowsOpenError(err error) error {
	if status, ok := errors.AsType[windows.NTStatus](err); ok {
		if status == windows.STATUS_OBJECT_NAME_NOT_FOUND ||
			status == windows.STATUS_OBJECT_PATH_NOT_FOUND {
			return os.ErrNotExist
		}
	}
	return errPassiveMetadata
}

func validPassiveWindowsHandle(handle windows.Handle, directory bool) bool {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &info) != nil {
		return false
	}
	const refused = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE |
		windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	kind, err := windows.GetFileType(handle)
	return err == nil && kind == windows.FILE_TYPE_DISK && info.FileAttributes&refused == 0 &&
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) == directory &&
		(directory || info.NumberOfLinks == 1)
}
