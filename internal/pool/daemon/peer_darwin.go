package daemon

import "golang.org/x/sys/unix"

func socketUID(fd int) (int64, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int64(cred.Uid), nil
}
