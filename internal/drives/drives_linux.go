//go:build linux && !demo

package drives

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/unix"

	"examburner/internal/burn"
)

func scan() ([]Drive, map[string][]string, error) {
	out, err := exec.Command("lsblk", "-J", "-b", "-o", "PATH,SIZE,MODEL,SERIAL,TRAN,TYPE,RO,LABEL,MOUNTPOINTS").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("lsblk failed: %w", err)
	}
	return parseLsblk(out)
}

func List() ([]Drive, error) {
	l, _, err := scan()
	for i, d := range l {
		if p, err := filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(d.ID)); err == nil {
			l[i].Port = usbPort(p)
		}
	}
	return l, err
}

type device struct {
	*os.File
	size int64
}

func (d device) Size() int64 { return d.size }

// Open unmounts the drive and opens it. O_EXCL makes the kernel refuse a disk
// that is still in use, and O_DIRECT makes the read-back come from the drive
// instead of from memory.
func Open(d Drive, write bool) (burn.Device, error) {
	_, mounts, err := scan()
	if err != nil {
		return nil, err
	}
	for _, m := range mounts[d.ID] {
		if out, err := exec.Command("umount", "--", m).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("could not unmount %s: %s", m, out)
		}
	}
	mode := os.O_RDONLY
	if write {
		mode = os.O_RDWR
	}
	f, err := os.OpenFile(d.ID, mode|unix.O_EXCL|unix.O_DIRECT|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFBLK {
		f.Close()
		return nil, errors.New("not a disk")
	}
	size, err := f.Seek(0, 2)
	if err != nil || size != d.Size {
		f.Close()
		return nil, errors.New("the drive changed")
	}
	return device{f, size}, nil
}

func Trigger([]Drive) {}

// Finish makes the kernel read the new partition table, then powers the port
// down where the system supports it.
func Finish(d Drive) {
	exec.Command("blockdev", "--rereadpt", d.ID).Run()
	exec.Command("udevadm", "settle", "--timeout=5").Run()
	exec.Command("eject", d.ID).Run()
}
