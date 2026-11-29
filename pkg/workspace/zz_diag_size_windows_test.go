//go:build windows

package workspace

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func unsafeSizeofAttributes(a *windows.OBJECT_ATTRIBUTES) uintptr { return unsafe.Sizeof(*a) }
