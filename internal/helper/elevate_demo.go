//go:build demo

package helper

import "os/exec"

// The demo writes to files, so it needs no administrator rights.
func elevate(exe, job string) error { return exec.Command(exe, "write-helper", job).Run() }
