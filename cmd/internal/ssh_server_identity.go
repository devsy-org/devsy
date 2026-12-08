package cmdinternal

import (
	"fmt"
	"os"
)

// verifyIdentity refuses to continue unless the real and effective IDs of
// this process match the required ones. A negative requirement is not
// checked. It reads the actual OS identity, not the account name the process
// was asked to switch to.
func verifyIdentity(requireUID, requireGID int) error {
	return checkIdentity(requireUID, requireGID, processIdentity{
		euid: os.Geteuid(), ruid: os.Getuid(), egid: os.Getegid(), rgid: os.Getgid(),
	})
}

type processIdentity struct {
	euid, ruid, egid, rgid int
}

func checkIdentity(requireUID, requireGID int, have processIdentity) error {
	uidOK := requireUID < 0 || (have.euid == requireUID && have.ruid == requireUID)
	gidOK := requireGID < 0 || (have.egid == requireGID && have.rgid == requireGID)
	if uidOK && gidOK {
		return nil
	}

	return fmt.Errorf(
		"identity mismatch: required uid=%d gid=%d, running as "+
			"euid=%d ruid=%d egid=%d rgid=%d",
		requireUID, requireGID, have.euid, have.ruid, have.egid, have.rgid,
	)
}
