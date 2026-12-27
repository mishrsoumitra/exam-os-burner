package main

import (
	"os"
	"os/exec"
	"runtime"
)

func openBrowser(u string) {
	if os.Getenv("EXAM_BURNER_NO_BROWSER") != "" {
		return
	}
	switch runtime.GOOS {
	case "darwin":
		exec.Command("/usr/bin/open", u).Start()
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	default:
		exec.Command("xdg-open", u).Start()
	}
}
