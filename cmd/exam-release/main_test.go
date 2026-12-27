package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func answers(s string) { stdin = bufio.NewReader(strings.NewReader(s)) }

func TestReleaseTool(t *testing.T) {
	null, err := os.Open(os.DevNull) // not a terminal, so passphrases come from answers
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = null
	d := t.TempDir()
	key, iso := filepath.Join(d, "k"), filepath.Join(d, "i.iso")
	os.WriteFile(iso, make([]byte, 2<<20), 0o600)
	answers("short\nshort\n")
	if keygen([]string{"-key", key}) == nil {
		t.Fatal("took a short passphrase")
	}
	answers("correct horse battery\ncorrect horse battery\n")
	if err := keygen([]string{"-key", key}); err != nil {
		t.Fatal(err)
	}
	answers("correct horse battery\ncorrect horse battery\n")
	if keygen([]string{"-key", key}) == nil {
		t.Fatal("overwrote a key")
	}
	args := []string{"-key", key, "-image", iso, "-release", "1", "-version", "v1", "-out", d}
	answers("wrong passphrase\n")
	if sign(args) == nil {
		t.Fatal("signed with the wrong passphrase")
	}
	answers("correct horse battery\n")
	if err := sign(args); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(key)
	var k keyFile
	json.Unmarshal(b, &k)
	v := []string{"-pub", k.Public, "-envelope", filepath.Join(d, "latest.json"), "-image", iso}
	if err := verify(v); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(iso, append(make([]byte, 2<<20-1), 1), 0o600)
	if verify(v) == nil {
		t.Fatal("accepted another image")
	}
}
