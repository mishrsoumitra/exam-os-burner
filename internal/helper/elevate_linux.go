//go:build linux && !demo

package helper

import (
	"os"
	"os/exec"
)

func elevate(exe, job string) error {
	if os.Geteuid() == 0 {
		return exec.Command(exe, "write-helper", job).Run()
	}
	return exec.Command("pkexec", exe, "write-helper", job).Run()
}
