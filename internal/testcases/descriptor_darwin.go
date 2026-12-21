package testcases

import (
	"errors"
	"strconv"

	"golang.org/x/sys/unix"
)

// /dev/fd may list a closed slot, including the directory used to read
// the snapshot. F_GETFD also works on kqueue descriptors that reject stat.
func descriptorOpen(name string) bool {
	fd, err := strconv.ParseUint(name, 10, 32)
	if err != nil {
		return false
	}
	_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return !errors.Is(err, unix.EBADF)
}
