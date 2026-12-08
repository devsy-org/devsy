//go:build windows

package gateway

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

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

// tokenOwner mirrors TOKEN_OWNER, which x/sys does not define.
type tokenOwner struct{ Owner *windows.SID }

// errForeignOwner means an object belongs to another account. That account
// keeps implicit READ_CONTROL and WRITE_DAC on it, so replacing the DACL
// would not keep it out.
var errForeignOwner = errors.New("owned by another account")

// trustedOwners are the SIDs a path or pipe of ours may be owned by: the
// current user, and the owner the token gives new objects (the Administrators
// group for an elevated token).
func trustedOwners() ([]*windows.SID, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("read current user: %w", err)
	}
	sids := []*windows.SID{user.User.Sid}
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &n)
	if n == 0 {
		return sids, nil
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &buf[0], n, &n); err != nil {
		return nil, fmt.Errorf("read token owner: %w", err)
	}
	if owner := (*tokenOwner)(unsafe.Pointer(&buf[0])).Owner; owner != nil {
		sids = append(sids, owner)
	}

	return sids, nil
}

func checkOwner(owner *windows.SID) error {
	if owner == nil {
		return fmt.Errorf("%w: no owner", errForeignOwner)
	}
	trusted, err := trustedOwners()
	if err != nil {
		return err
	}
	for _, sid := range trusted {
		if owner.Equals(sid) {
			return nil
		}
	}

	return fmt.Errorf("%w: %s", errForeignOwner, owner.String())
}

// requireOwnedByUser rejects an existing path whose owner is another account.
func requireOwnedByUser(path string) error {
	sd, err := windows.GetNamedSecurityInfo(
		path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("read owner of %s: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read owner of %s: %w", path, err)
	}
	if err := checkOwner(owner); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	return nil
}

func restrictToOwner(path string, dir bool) error {
	if err := requireOwnedByUser(path); err != nil {
		return err
	}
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
