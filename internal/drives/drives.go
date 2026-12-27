// Package drives finds USB drives and opens them for writing.
package drives

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// MaxSize hides large USB disks, which are more likely to be someone's backup
// than a pen drive.
const MaxSize = 260e9

type Drive struct {
	ID     string `json:"id"` // device path
	Name   string `json:"name"`
	Serial string `json:"serial"`
	Size   int64  `json:"size"`
	Port   string `json:"port"`   // USB port, because cheap sticks repeat serial numbers
	Labels string `json:"labels"` // what is on it now, so people can recognise it
}

// Same reports whether d is still the drive the person chose. Device paths are
// reused when a stick is swapped, so the path alone is not enough.
func (d Drive) Same(o Drive) bool {
	return d.ID == o.ID && d.Name == o.Name && d.Serial == o.Serial && d.Size == o.Size && d.Port == o.Port
}

// Find lists the drives again and returns the chosen one if it is unchanged.
func Find(want Drive) (Drive, error) {
	all, err := List()
	if err != nil {
		return Drive{}, err
	}
	for _, d := range all {
		if d.Same(want) {
			return d, nil
		}
	}
	return Drive{}, fmt.Errorf("%s is no longer the drive you chose", want.ID)
}

func okSize(n int64) bool { return n > 0 && n <= MaxSize }

type lsblkDev struct {
	Path        string     `json:"path"`
	Size        int64      `json:"size"`
	Model       *string    `json:"model"`
	Serial      *string    `json:"serial"`
	Tran        *string    `json:"tran"`
	Type        string     `json:"type"`
	RO          bool       `json:"ro"`
	Label       *string    `json:"label"`
	Mountpoints []*string  `json:"mountpoints"`
	Children    []lsblkDev `json:"children"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func (d lsblkDev) walk(f func(lsblkDev)) {
	f(d)
	for _, c := range d.Children {
		c.walk(f)
	}
}

func (d lsblkDev) mounts() (m []string) {
	d.walk(func(c lsblkDev) {
		for _, p := range c.Mountpoints {
			if s := str(p); s != "" {
				m = append(m, s)
			}
		}
	})
	return
}

// parseLsblk keeps whole USB disks that hold no part of the running system.
func parseLsblk(out []byte) ([]Drive, map[string][]string, error) {
	var v struct {
		Blockdevices []lsblkDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, nil, err
	}
	list, mounts := []Drive{}, map[string][]string{}
	for _, d := range v.Blockdevices {
		if d.Type != "disk" || str(d.Tran) != "usb" || d.RO || !okSize(d.Size) {
			continue
		}
		system := false
		for _, m := range d.mounts() {
			if !strings.HasPrefix(m, "/media/") && !strings.HasPrefix(m, "/run/media/") && !strings.HasPrefix(m, "/mnt/") {
				system = true
			}
		}
		if system {
			continue
		}
		var labels []string
		d.walk(func(c lsblkDev) {
			if l := str(c.Label); l != "" {
				labels = append(labels, l)
			}
		})
		list = append(list, Drive{ID: d.Path, Name: str(d.Model), Serial: str(d.Serial), Size: d.Size, Labels: strings.Join(labels, ", ")})
		mounts[d.Path] = d.mounts()
	}
	return list, mounts, nil
}

// macInfo is the part of "diskutil info -plist" that is used here.
type macInfo struct {
	DeviceIdentifier   string
	BusProtocol        string
	MediaName          string
	DeviceTreePath     string
	Size               int64
	Internal           bool
	WholeDisk          bool
	WritableMedia      bool
	VirtualOrPhysical  string
	ParentWholeDisk    string
	APFSPhysicalStores []struct{ APFSPhysicalStore string }
}

// macDrive decides whether a disk may be offered. system holds the whole disks
// that macOS itself runs from.
func macDrive(i macInfo, system map[string]bool) (Drive, bool) {
	if i.BusProtocol != "USB" || i.Internal || !i.WholeDisk || !i.WritableMedia || i.VirtualOrPhysical == "Virtual" || !okSize(i.Size) || system[i.DeviceIdentifier] {
		return Drive{}, false
	}
	// diskutil gives no serial number, so Serial stays empty here.
	return Drive{ID: "/dev/" + i.DeviceIdentifier, Name: strings.TrimSpace(i.MediaName), Port: i.DeviceTreePath, Size: i.Size}, true
}

// wholeDisk turns disk4s2 into disk4.
func wholeDisk(id string) string {
	id = strings.TrimPrefix(id, "/dev/")
	if rest, ok := strings.CutPrefix(id, "disk"); ok {
		if n := strings.IndexByte(rest, 's'); n > 0 {
			return "disk" + rest[:n]
		}
	}
	return id
}

type winDisk struct {
	Number       int
	FriendlyName string
	SerialNumber string
	Size         int64
	BusType      string
	IsBoot       bool
	IsSystem     bool
	IsReadOnly   bool
	Location     string
	Letters      string
}

func parseWin(out []byte) ([]Drive, error) {
	list := []Drive{}
	if len(strings.TrimSpace(string(out))) == 0 {
		return list, nil
	}
	var ds []winDisk
	if err := json.Unmarshal(out, &ds); err != nil {
		return nil, err
	}
	for _, d := range ds {
		if d.BusType != "USB" || d.IsBoot || d.IsSystem || d.IsReadOnly || !okSize(d.Size) {
			continue
		}
		list = append(list, Drive{ID: fmt.Sprintf(`\\.\PhysicalDrive%d`, d.Number), Name: strings.TrimSpace(d.FriendlyName), Serial: strings.TrimSpace(d.SerialNumber), Size: d.Size, Port: strings.TrimSpace(d.Location), Labels: d.Letters})
	}
	return list, nil
}

var portRE = regexp.MustCompile(`/(\d+-\d+(?:\.\d+)*)/\d+-[\d.]+:`)

// usbPort takes the port, such as 1-4.2, out of a /sys device path.
func usbPort(sys string) string {
	if m := portRE.FindAllStringSubmatch(sys, -1); m != nil {
		return m[len(m)-1][1]
	}
	return ""
}
