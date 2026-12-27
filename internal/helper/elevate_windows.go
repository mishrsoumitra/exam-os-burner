//go:build windows && !demo

package helper

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// The paths travel in the environment, so nothing in them is read as a command.
func elevate(exe, job string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	c := exec.Command(dir+`\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command",
		`$ErrorActionPreference='Stop'; Start-Process -FilePath $env:EXAM_BURNER_EXE -ArgumentList ('write-helper "' + $env:EXAM_BURNER_JOB + '"') -Verb RunAs -WindowStyle Hidden -Wait`)
	c.Env = append(os.Environ(), "EXAM_BURNER_EXE="+exe, "EXAM_BURNER_JOB="+job)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c.Run()
}
