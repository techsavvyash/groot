package cli

import (
	"os"

	"golang.org/x/sys/unix"
)

func publishApplication(root *os.Root, source, target string) error {
	parent, err := root.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.Fd())
	return unix.RenameatxNp(fd, source, fd, target, unix.RENAME_EXCL)
}
