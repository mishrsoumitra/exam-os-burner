// exam-release makes the signing key and signs new images. Only the person who
// publishes images needs it.
package main

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/term"

	"examburner/internal/release"
)

const usage = `exam-release keygen -key FILE
exam-release sign   -key FILE -image ISO -release N -version TEXT [-days 60] [-out DIR]
exam-release verify -pub KEY -envelope FILE [-image ISO]`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	default:
		err = errors.New(usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "exam-release:", err)
		os.Exit(1)
	}
}

type keyFile struct {
	Public string `json:"public"`
	Salt   []byte `json:"salt"`
	Nonce  []byte `json:"nonce"`
	Sealed []byte `json:"sealed"`
}

func seal(pass string, salt []byte) (cipher.AEAD, error) {
	k, err := scrypt.Key([]byte(pass), salt, 1<<17, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

var stdin = bufio.NewReader(os.Stdin)

func passphrase(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		s, err := stdin.ReadString('\n')
		if err == io.EOF && s != "" {
			err = nil
		}
		return strings.TrimRight(s, "\r\n"), err
	}
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	path := fs.String("key", "exam-signing.key", "file to create")
	fs.Parse(args)
	p, err := passphrase("New passphrase (12 characters or more): ")
	if err != nil {
		return err
	}
	if len(p) < 12 {
		return errors.New("the passphrase is too short")
	}
	again, err := passphrase("Again: ")
	if err != nil {
		return err
	}
	if p != again {
		return errors.New("the passphrases differ")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	k := keyFile{Public: base64.StdEncoding.EncodeToString(pub), Salt: make([]byte, 16), Nonce: make([]byte, 12)}
	rand.Read(k.Salt)
	rand.Read(k.Nonce)
	g, err := seal(p, k.Salt)
	if err != nil {
		return err
	}
	k.Sealed = g.Seal(nil, k.Nonce, priv.Seed(), nil)
	b, _ := json.MarshalIndent(k, "", "  ")
	f, err := os.OpenFile(*path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // never overwrites a key
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println("Public key for trusted_keys in config.json:")
	fmt.Println(k.Public)
	return nil
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var k keyFile
	if err := json.Unmarshal(b, &k); err != nil || len(k.Nonce) != 12 {
		return nil, errors.New("not a signing key file")
	}
	p, err := passphrase("Passphrase: ")
	if err != nil {
		return nil, err
	}
	g, err := seal(p, k.Salt)
	if err != nil {
		return nil, err
	}
	seed, err := g.Open(nil, k.Nonce, k.Sealed, nil)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("wrong passphrase")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	key := fs.String("key", "exam-signing.key", "signing key file")
	image := fs.String("image", "", "ISO to sign")
	n := fs.Int64("release", 0, "release number, higher than every one before")
	version := fs.String("version", "", "version text for people")
	days := fs.Int("days", 60, "days until the app refuses this release")
	out := fs.String("out", ".", "folder for latest.json")
	fs.Parse(args)
	if *image == "" || *version == "" || *days < 1 {
		return errors.New(usage)
	}
	sum, size, err := hashFile(*image)
	if err != nil {
		return err
	}
	k, err := loadKey(*key)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	m := release.Manifest{Product: release.Product, Release: *n, Version: *version, File: fmt.Sprintf("images/exam-os-r%d-%s.iso", *n, sum[:12]),
		Size: size, SHA256: sum, Created: now, Expires: now.AddDate(0, 0, *days)}
	env, err := release.Sign(m, k)
	if err != nil {
		return err
	}
	path := filepath.Join(*out, "latest.json")
	if err := os.WriteFile(path, append(env, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("Signed release %d, SHA-256 %s, valid until %s.\nUpload the image first, then the description:\n", m.Release, sum, m.Expires.Format("2 January 2006"))
	fmt.Printf("  aws s3 cp %q s3://YOUR-BUCKET/%s\n  aws s3 cp %q s3://YOUR-BUCKET/release/latest.json\n", *image, m.File, path)
	return nil
}

func verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pub := fs.String("pub", "", "public key")
	env := fs.String("envelope", "latest.json", "signed description")
	image := fs.String("image", "", "ISO to compare")
	fs.Parse(args)
	keys, err := release.ParseKeys([]string{*pub})
	if err != nil {
		return err
	}
	b, err := os.ReadFile(*env)
	if err != nil {
		return err
	}
	m, err := release.Verify(b, keys, time.Now())
	if err != nil {
		return err
	}
	if *image != "" {
		sum, size, err := hashFile(*image)
		if err != nil {
			return err
		}
		if sum != m.SHA256 || size != m.Size {
			return errors.New("the image is not the signed one")
		}
	}
	fmt.Printf("Good: release %d, version %s, expires %s\n", m.Release, m.Version, m.Expires.Format("2 January 2006"))
	return nil
}
