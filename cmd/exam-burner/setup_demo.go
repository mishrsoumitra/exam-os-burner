//go:build demo

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"examburner/internal/config"
	"examburner/internal/drives"
	"examburner/internal/release"
	"examburner/internal/standin"
)

// This key is public on purpose. Only the demo build trusts it.
func demoKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte("demo"), 8))
}

func trustedKeys() ([]string, error) {
	return []string{base64.StdEncoding.EncodeToString(demoKey().Public().(ed25519.PublicKey))}, nil
}

func setup() (*config.Config, string, func(), error) {
	dir, err := os.MkdirTemp("", "exam-burner-demo-*")
	if err != nil {
		return nil, "", nil, err
	}
	for i, mb := range []int64{128, 128, 128, 32} {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%d.drive", i+1)))
		if err != nil {
			return nil, "", nil, err
		}
		f.Truncate(mb << 20)
		f.Close()
	}
	os.Setenv(drives.DirEnv, dir)

	img := bytes.Repeat([]byte("exam image demo\n"), 6<<20) // 96 MB
	sum := sha256.Sum256(img)
	env, err := release.Sign(release.Manifest{Product: release.Product, Release: 1, Version: "demo", File: "images/demo.iso",
		Size: int64(len(img)), SHA256: hex.EncodeToString(sum[:]), Created: time.Now(), Expires: time.Now().Add(24 * time.Hour)}, demoKey())
	if err != nil {
		return nil, "", nil, err
	}
	s := standin.New()
	s.Put("release/latest.json", env)
	s.Put("images/demo.iso", img)
	keys, _ := trustedKeys()
	c := s.Config(keys...)
	c.Demo = true
	return c, filepath.Join(dir, "data"), func() { s.Close(); os.RemoveAll(dir) }, nil
}
