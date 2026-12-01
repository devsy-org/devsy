package dependencies

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func inspectLookupFile(ctx context.Context, path string) (lookupFile, error) {
	metadata := &nativeWindowsLookup{files: make(map[uintptr]*os.File)}
	return inspectWindowsLookup(ctx, path, metadata)
}

const (
	// Metadata only: the open never asks to read or write file data.
	windowsLookupAccess = windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	// REPARSE_POINT keeps a link from being followed, and NO_RECALL keeps a cloud
	// placeholder from being downloaded by an inspection.
	windowsLookupOptions = windows.FILE_OPEN_REPARSE_POINT |
		windows.FILE_OPEN_NO_RECALL |
		windows.FILE_SYNCHRONOUS_IO_NONALERT
)

type nativeWindowsLookup struct {
	files map[uintptr]*os.File
}

func (*nativeWindowsLookup) driveTarget(drive string) (string, error) {
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return "", err
	}
	// Query the DOS-device namespace without opening the mapped filesystem.
	const bufferSize = 1024
	buffer := make([]uint16, bufferSize)
	_, err = windows.QueryDosDevice(name, &buffer[0], bufferSize)
	return windows.UTF16ToString(buffer), err
}

func (m *nativeWindowsLookup) open(request windowsLookupOpen) (uintptr, error) {
	objectName, err := windows.NewNTUnicodeString(request.name)
	if err != nil {
		return 0, errors.Join(errLookupDeferred, err)
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(request.parent), ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	// FILE_OPEN_REPARSE_POINT protects only the last component. The caller
	// supplies one child at a time, anchored to a previously inspected handle.
	// FILE_DIRECTORY_FILE is left out on purpose: next to FILE_OPEN_NO_RECALL it
	// fails with an invalid parameter status on a volume root. The walk refuses
	// a parent that its own handle does not report as a directory instead.
	var handle windows.Handle
	err = windows.NtCreateFile(
		&handle,
		windowsLookupAccess,
		&attributes,
		&windows.IO_STATUS_BLOCK{},
		nil,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windowsLookupOptions,
		0,
		0,
	)
	if err != nil {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return 0, openError(err)
	}
	key := uintptr(handle)
	m.files[key] = os.NewFile(key, request.name)
	return key, nil
}

// openError reports a file as missing only for a definite not-found code, and
// as inaccessible only for access denied. Go also treats a bad network path as
// not existing, and a sharing violation or any status not listed here says
// nothing about the file, so those defer.
func openError(err error) error {
	if status, ok := errors.AsType[windows.NTStatus](err); ok {
		if status == windows.STATUS_NOT_A_DIRECTORY {
			return fs.ErrNotExist
		}
		err = status.Errno()
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		switch errno {
		case windows.ERROR_FILE_NOT_FOUND,
			windows.ERROR_PATH_NOT_FOUND,
			windows.ERROR_ACCESS_DENIED:
			return errno
		}
	}
	return errors.Join(errLookupDeferred, err)
}

func (m *nativeWindowsLookup) stat(handle uintptr) (fs.FileInfo, bool, error) {
	// File.Stat captures identity from this handle; os.SameFile will not reopen
	// a lexical path later. No path-based Lstat, Stat, EvalSymlinks or Readlink.
	info, err := m.files[handle].Stat()
	if err != nil {
		return nil, false, err
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return nil, false, errLookupDeferred
	}
	return info, data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// Both flags are zero; they are named to say which form of path is asked for.
const (
	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0
	// A path longer than a Windows path can be is never read back.
	maxFinalPathChars     = maxWindowsLookupPath + 8
	initialFinalPathChars = 260
)

func (m *nativeWindowsLookup) finalPath(handle uintptr) (string, error) {
	size := uint32(initialFinalPathChars)
	for size <= maxFinalPathChars {
		buffer := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(
			windows.Handle(handle), &buffer[0], size, fileNameNormalized|volumeNameDOS,
		)
		if err != nil {
			return "", err
		}
		if n < size {
			return windows.UTF16ToString(buffer[:n]), nil
		}
		size = max(n, size+1)
	}
	return "", errLookupDeferred
}

func (m *nativeWindowsLookup) close(handle uintptr) {
	_ = m.files[handle].Close()
	delete(m.files, handle)
}
