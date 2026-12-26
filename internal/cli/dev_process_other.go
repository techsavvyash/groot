//go:build !unix

package cli

import (
	"os"
	"os/exec"
)

func configureDevBuildCancellation(*exec.Cmd) {}

func attachDevLive(*exec.Cmd) (*os.File, *os.File, error) { return nil, nil, nil }
