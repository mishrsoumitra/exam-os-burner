//go:build darwin && !demo

package drives

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"

	"examburner/internal/burn"
)

func plist(v any, args ...string) error {
	out, err := exec.Command("/usr/sbin/diskutil", args...).Output()
	if err != nil {
		return fmt.Errorf("diskutil failed: %w", err)
	}
	c := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	c.Stdin = bytes.NewReader(out)
	j, err := c.Output()
	if err != nil {
		return fmt.Errorf("plutil failed: %w", err)
	}
	return json.Unmarshal(j, v)
}

func List() ([]Drive, error) {
	var root macInfo
	if err := plist(&root, "info", "-plist", "/"); err != nil {
		return nil, err
	}
	system := map[string]bool{wholeDisk(root.ParentWholeDisk): true, wholeDisk(root.DeviceIdentifier): true}
	for _, s := range root.APFSPhysicalStores {
		system[wholeDisk(s.APFSPhysicalStore)] = true
	}
	var all struct {
		AllDisksAndPartitions []struct {
			DeviceIdentifier string
			VolumeName       string
			Partitions       []struct{ VolumeName string }
		}
	}
	if err := plist(&all, "list", "-plist", "external", "physical"); err != nil {
		return nil, err
	}
	list := []Drive{}
	for _, a := range all.AllDisksAndPartitions {
		var i macInfo
		if err := plist(&i, "info", "-plist", a.DeviceIdentifier); err != nil {
			continue // unplugged meanwhile
		}
		d, ok := macDrive(i, system)
		if !ok {
			continue
		}
		var labels []string
		if a.VolumeName != "" {
			labels = append(labels, a.VolumeName)
		}
		for _, p := range a.Partitions {
			if p.VolumeName != "" {
				labels = append(labels, p.VolumeName)
			}
		}
		d.Labels = strings.Join(labels, ", ")
		list = append(list, d)
	}
	return list, nil
}

// From <sys/disk.h>.
const (
	dkiocGetBlockSize     = 0x40046418
	dkiocGetBlockCount    = 0x40086419
	dkiocSynchronizeCache = 0x20006416
)

type device struct {
	*os.File
	size int64
}

func (d device) Size() int64 { return d.size }

func (d device) Sync() error {
	err := unix.IoctlSetInt(int(d.Fd()), dkiocSynchronizeCache, 0)
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.ENOTSUP) {
		return nil // raw devices are unbuffered; the drive has no cache to flush
	}
	return err
}

func raw(id string) string { return strings.Replace(id, "/dev/disk", "/dev/rdisk", 1) }

func Open(d Drive, write bool) (burn.Device, error) {
	if out, err := exec.Command("/usr/sbin/diskutil", "unmountDisk", d.ID).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("could not unmount the drive: %s", bytes.TrimSpace(out))
	}
	mode := os.O_RDONLY
	if write {
		mode = os.O_RDWR
	}
	f, err := os.OpenFile(raw(d.ID), mode|unix.O_EXCL|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.EPERM) {
		return nil, errors.New("macOS blocked access to the drive. Open System Settings, Privacy & Security, Files and Folders (or Full Disk Access), allow this app, then try again")
	}
	if err != nil {
		return nil, err
	}
	bs, err1 := unix.IoctlGetInt(int(f.Fd()), dkiocGetBlockSize)
	bc, err2 := unix.IoctlGetInt(int(f.Fd()), dkiocGetBlockCount)
	bs &= 0xffffffff // the kernel fills 32 bits
	if err1 != nil || err2 != nil || int64(bs)*int64(bc) != d.Size {
		f.Close()
		return nil, errors.New("the drive changed")
	}
	return device{f, d.Size}, nil
}

// Trigger opens the drives as the normal user. This always fails, but it makes
// macOS ask for the Removable Volumes permission, which a process started with
// administrator rights cannot ask for itself.
func Trigger(ds []Drive) {
	for _, d := range ds {
		if f, err := os.OpenFile(d.ID, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	}
}

func Finish(d Drive) { exec.Command("/usr/sbin/diskutil", "eject", d.ID).Run() }
