//go:build darwin && !demo

package helper

import "os/exec"

func elevate(exe, job string) error {
	return exec.Command("/usr/bin/osascript",
		"-e", "on run argv",
		"-e", `do shell script (quoted form of item 1 of argv) & " write-helper " & (quoted form of item 2 of argv) with prompt "Exam Burner needs permission to write to the USB drives you chose." with administrator privileges`,
		"-e", "end run",
		exe, job).Run()
}
