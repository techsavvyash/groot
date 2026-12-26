//go:build !unix

package cli

import "os/exec"

func configureDevBuildCancellation(*exec.Cmd) {}
