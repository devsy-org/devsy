package pathutil

import "strings"

// IsWindowsAbs reports whether value looks like a Windows drive-letter or UNC
// path, regardless of the current operating system.
func IsWindowsAbs(value string) bool {
	if len(value) >= 2 && value[1] == ':' {
		c := value[0]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return strings.HasPrefix(value, `\\`) || strings.HasPrefix(value, `//`)
}
