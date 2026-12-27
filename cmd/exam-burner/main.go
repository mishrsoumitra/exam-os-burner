// Exam Burner downloads the signed exam image and writes it to USB drives.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"examburner/internal/helper"
	"examburner/internal/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Exam Burner:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 3 && os.Args[1] == "write-helper" {
		keys, err := trustedKeys()
		if err != nil {
			return err
		}
		return helper.Run(os.Args[2], keys)
	}
	cfg, dir, cleanup, err := setup()
	if err != nil {
		return err
	}
	defer cleanup()
	a, err := ui.New(cfg, dir)
	if err != nil {
		return err
	}
	defer a.Close()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() { <-sig; a.Quit() }()
	return a.Serve(func(u string) {
		fmt.Println("Exam Burner is open in your browser. If it is not, open this address once:")
		fmt.Println(u)
		openBrowser(u)
	})
}
