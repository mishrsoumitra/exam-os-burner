//go:build linux && !demo

package helper

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"examburner/internal/drives"
	"examburner/internal/release"
	"examburner/internal/student"
)

var signer = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "write-helper" {
		if err := Run(os.Args[2], []string{base64.StdEncoding.EncodeToString(signer.Public().(ed25519.PublicKey))}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestVM erases USB drives, so it only runs inside test/vm.sh, which attaches
// emulated ones. It uses the same code as the app: real drive listing,
// unmounting, exclusive opening and unbuffered writing.
func TestVM(t *testing.T) {
	image := os.Getenv("EXAM_BURNER_VM_IMAGE")
	if v, _ := os.ReadFile("/sys/class/dmi/id/sys_vendor"); image == "" || os.Getpid() == 1 || !strings.HasPrefix(string(v), "QEMU") {
		t.Skip("only for test/vm.sh")
	}
	f, err := os.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	size, _ := io.Copy(h, f)
	f.Close()
	env, err := release.Sign(release.Manifest{Product: release.Product, Release: 1, Version: "vm", File: "images/vm.iso", Size: size,
		SHA256: hex.EncodeToString(h.Sum(nil)), Expires: time.Now().Add(24 * time.Hour)}, signer)
	if err != nil {
		t.Fatal(err)
	}
	l, err := drives.List()
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]drives.Drive{}
	for _, d := range l {
		t.Logf("%+v", d)
		by[d.Serial] = d
		if d.Port == "" {
			t.Error("no USB port for", d.ID)
		}
	}
	// SYSTEM is mounted at /srv and the internal disk is not USB.
	if len(l) != 3 || by["GOOD1"].Labels != "PHOTOS" || by["GOOD2"].ID == "" || by["SMALL"].ID == "" {
		t.Fatal("wrong drives offered")
	}
	people := map[string]student.Student{"GOOD1": {"student_id": "S-0001", "name": "Example Student", "test_id": "DEMO"}}
	run := func(mode string, l []drives.Drive) map[string]Event {
		var mu sync.Mutex
		last := map[string]Event{}
		start := time.Now()
		var ts []Target
		for _, d := range l {
			ts = append(ts, Target{d, people[d.Serial]})
		}
		if err := Start(context.Background(), t.TempDir(), Job{Mode: mode, Envelope: env, Image: image, Drives: ts}, func(e Event) {
			mu.Lock()
			last[e.Drive] = e
			mu.Unlock()
		}); err != nil {
			t.Fatal(err)
		}
		t.Log(mode, time.Since(start).Round(time.Second), last)
		return last
	}
	got := run(ModeWrite, l)
	if got[by["GOOD1"].ID].Stage != "done" || got[by["GOOD2"].ID].Stage != "done" {
		t.Error("writing failed")
	}
	if got[by["GOOD1"].ID].StudentID != "S-0001" || got[by["GOOD2"].ID].StudentID != "" {
		t.Error("wrong student details")
	}
	if e := got[by["SMALL"].ID]; e.Stage != "failed" || !strings.Contains(e.Error, "too small") {
		t.Error("the small drive was not refused")
	}
	if b, _ := os.ReadFile("/proc/mounts"); strings.Contains(string(b), "/media/photos") {
		t.Error("the drive is still mounted")
	}
	// A drive that is in use must be refused even if a job names it.
	sys, _ := exec.Command("findmnt", "-no", "SOURCE", "/srv").Output()
	e := run(ModeWrite, []drives.Drive{{ID: strings.TrimSpace(string(sys)), Serial: "SYSTEM"}})
	for _, x := range e {
		if x.Stage != "failed" {
			t.Error("wrote to a drive in use")
		}
	}
	id := strings.TrimSpace(string(sys))
	size1, _ := exec.Command("blockdev", "--getsize64", id).Output()
	n, _ := strconv.ParseInt(strings.TrimSpace(string(size1)), 10, 64)
	if _, err := drives.Open(drives.Drive{ID: id, Size: n}, true); !errors.Is(err, syscall.EBUSY) {
		t.Error("the kernel let a drive in use be opened for writing:", err)
	}
	// Written drives are ejected, so load this one again, like plugging it in.
	if l, _ := drives.List(); len(l) != 1 {
		t.Error("written drives were not ejected:", l)
	}
	exec.Command("eject", "-t", by["GOOD2"].ID).Run()
	exec.Command("udevadm", "settle").Run()
	if got := run(ModeCheck, []drives.Drive{by["GOOD2"]}); got[by["GOOD2"].ID].Stage != "done" {
		t.Error("check mode failed")
	}
}
