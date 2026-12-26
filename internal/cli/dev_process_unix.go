//go:build unix

package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func configureDevBuildCancellation(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func attachDevLive(command *exec.Cmd) (*os.File, *os.File, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	command.ExtraFiles = append(command.ExtraFiles, writer)
	command.Env = append(command.Env, "GROOT_LIVE_FD=3")
	return reader, writer, nil
}
