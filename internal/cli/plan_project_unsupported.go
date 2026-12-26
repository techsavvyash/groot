//go:build !darwin && !linux

package cli

import (
	"errors"
	"os"
)

func publishApplication(_ *os.Root, _, _ string) error {
	return errors.New("atomic project creation is unavailable on this platform")
}
