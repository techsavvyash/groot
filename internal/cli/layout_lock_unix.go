//go:build linux || darwin

package cli

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Lock the project directory itself. No persistent lock files, stale PIDs,
// or races with removing the directory being cleaned.
func lockLayout(path string, exclusive bool) (func(), error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	for {
		err = unix.Flock(int(dir.Fd()), mode|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		dir.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.New("project is busy. Stop groot dev or wait for the other Groot command to finish")
		}
		return nil, fmt.Errorf("lock project directory: %w", err)
	}
	return func() { dir.Close() }, nil
}
