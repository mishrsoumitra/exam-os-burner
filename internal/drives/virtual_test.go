//go:build !demo

package drives

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"os"
	"strconv"
	"testing"

	"examburner/internal/burn"
)

// Runs the real listing commands of this operating system. It only reads.
func TestListWorksHere(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("runs in CI")
	}
	l, err := List()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d USB drives", len(l))
}

// TestVirtualDisk erases the disk it is given. CI attaches an empty disk image
// for it, so that opening and writing are tested on macOS and Windows too.
func TestVirtualDisk(t *testing.T) {
	id := os.Getenv("EXAM_BURNER_VIRTUAL_DISK")
	if id == "" || os.Getenv("CI") == "" {
		t.Skip("needs a virtual disk from CI")
	}
	size, err := strconv.ParseInt(os.Getenv("EXAM_BURNER_VIRTUAL_SIZE"), 10, 64)
	if err != nil || size > 200<<20 {
		t.Fatal("not the virtual disk", size, err)
	}
	if _, err := Open(Drive{ID: id, Size: size + 512}, false); err == nil {
		t.Fatal("a drive with another size was opened")
	}
	img := make([]byte, 30<<20+2048)
	rand.New(rand.NewSource(3)).Read(img)
	h := sha256.Sum256(img)
	sum := hex.EncodeToString(h[:])
	d := Drive{ID: id, Size: size}
	for range 2 { // the second time there is something to erase
		dev, err := Open(d, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := burn.Write(context.Background(), bytes.NewReader(img), int64(len(img)), sum, []byte("extra"), dev, func(string, int64, int64) {}); err != nil {
			t.Fatal(err)
		}
		if err := dev.Close(); err != nil {
			t.Fatal(err)
		}
	}
	dev, err := Open(d, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if err := burn.Check(context.Background(), int64(len(img)), sum, dev, func(string, int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if b, err := burn.ReadExtra(dev, 5); err != nil || string(b) != "extra" {
		t.Fatal(b, err)
	}
}
