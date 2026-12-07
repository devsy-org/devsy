//go:build windows

package gateway

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

const dirMode = 0o700

// prepareDir creates dir and replaces its ACL with one that grants only the
// current user access, inherited by files created inside.
func prepareDir(dir string) error {
	if err := os.MkdirAll(dir, dirMode); err != nil { //nolint:gosec // the gateway directory
		return err
	}
	info, err := os.Lstat(dir) //nolint:gosec // the gateway directory
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("gateway path is not a plain directory")
	}

	return restrictToOwner(dir, true)
}

// secureFile verifies a private file is a regular file and restricts it to
// the current user.
func secureFile(path string) error {
	if _, err := lstatRegular(path); err != nil {
		return err
	}

	return restrictToOwner(path, false)
}

func openNoFollow(path string) (*os.File, error) {
	return os.Open(path) //nolint:gosec // inside the private gateway directory
}

// OwnerSID returns the string SID of the current user.
func OwnerSID() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("read current user: %w", err)
	}

	return user.User.Sid.String(), nil
}

func restrictToOwner(path string, dir bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("read current user: %w", err)
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if dir {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("build owner ACL: %w", err)
	}

	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil,
	)
}
