//go:build !darwin && !linux

package upgrade

import (
	"context"
	"errors"
	"os"
)

func install(_ context.Context, _ string, _ os.FileInfo, _, _ string, _ func(context.Context, string) error) error {
	return errors.New("in-place Groot upgrades are supported on macOS and Linux")
}
