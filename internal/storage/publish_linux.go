package storage

import (
	"os"

	"golang.org/x/sys/unix"
)

func publish(parent *os.Root, tmp, name string) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if err = unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return dir.Sync()
}
