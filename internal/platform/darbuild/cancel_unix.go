//go:build unix

package darbuild

import (
	"os/exec"
	"syscall"
)

func cancelWithChildren(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if syscall.Kill(-c.Process.Pid, syscall.SIGKILL) == nil {
			return nil
		}
		return c.Process.Kill()
	}
}
