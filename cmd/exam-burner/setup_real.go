//go:build !demo

package main

import (
	"os"
	"path/filepath"

	"examburner/internal/config"
)

func trustedKeys() ([]string, error) {
	c, err := config.Load()
	if err != nil {
		return nil, err
	}
	return c.Keys, nil
}

func setup() (*config.Config, string, func(), error) {
	c, err := config.Load()
	if err != nil {
		return nil, "", nil, err
	}
	d, err := os.UserConfigDir()
	return c, filepath.Join(d, "ExamBurner"), func() {}, err
}
