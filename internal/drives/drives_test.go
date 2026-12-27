package drives

import (
	"encoding/json"
	"testing"
)

const lsblk = `{"blockdevices":[
{"path":"/dev/nvme0n1","size":512110190592,"model":"SSD","serial":"A","tran":"nvme","type":"disk","ro":false,"label":null,"mountpoints":[null],"children":[{"path":"/dev/nvme0n1p1","size":1,"model":null,"serial":null,"tran":"nvme","type":"part","ro":false,"label":null,"mountpoints":["/"]}]},
{"path":"/dev/sda","size":31000000000,"model":"Ultra ","serial":"S1","tran":"usb","type":"disk","ro":false,"label":null,"mountpoints":[null],"children":[{"path":"/dev/sda1","size":1,"model":null,"serial":null,"tran":null,"type":"part","ro":false,"label":"PHOTOS","mountpoints":["/media/me/PHOTOS"]}]},
{"path":"/dev/sdb","size":31000000000,"model":"Boot stick","serial":"S2","tran":"usb","type":"disk","ro":false,"label":null,"mountpoints":[null],"children":[{"path":"/dev/sdb1","size":1,"model":null,"serial":null,"tran":null,"type":"part","ro":false,"label":null,"mountpoints":[null],"children":[{"path":"/dev/mapper/x","size":1,"model":null,"serial":null,"tran":null,"type":"crypt","ro":false,"label":null,"mountpoints":["/home"]}]}]},
{"path":"/dev/sdc","size":2000000000000,"model":"Backup","serial":"S3","tran":"usb","type":"disk","ro":false,"label":null,"mountpoints":[null]},
{"path":"/dev/sdd","size":0,"model":"Reader","serial":"S4","tran":"usb","type":"disk","ro":false,"label":null,"mountpoints":[null]},
{"path":"/dev/sde","size":31000000000,"model":"Locked","serial":"S5","tran":"usb","type":"disk","ro":true,"label":null,"mountpoints":[null]},
{"path":"/dev/sdf","size":31000000000,"model":"Internal","serial":"S6","tran":"sata","type":"disk","ro":false,"label":null,"mountpoints":[null]}]}`

func TestLinuxOffersOnlySafeDrives(t *testing.T) {
	l, m, err := parseLsblk([]byte(lsblk))
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0] != (Drive{ID: "/dev/sda", Name: "Ultra", Serial: "S1", Size: 31000000000, Labels: "PHOTOS"}) {
		t.Fatalf("%+v", l)
	}
	if len(m["/dev/sda"]) != 1 {
		t.Fatal(m)
	}
}

func TestUSBPort(t *testing.T) {
	for in, want := range map[string]string{
		"/sys/devices/pci0000:00/0000:00:14.0/usb1/1-4/1-4.2/1-4.2:1.0/host6/target6:0:0/6:0:0:0/block/sda": "1-4.2",
		"/sys/devices/pci0000:00/0000:00:14.0/usb2/2-1/2-1:1.0/host6/target6:0:0/6:0:0:0/block/sda":         "2-1",
		"/sys/devices/pci0000:00/0000:00:1f.2/ata1/host0/block/sda":                                         "",
	} {
		if got := usbPort(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestMac(t *testing.T) {
	good := macInfo{DeviceIdentifier: "disk4", BusProtocol: "USB", MediaName: "Ultra Media", DeviceTreePath: "IODeviceTree:/x", Size: 31e9, WholeDisk: true, WritableMedia: true, VirtualOrPhysical: "Physical"}
	if d, ok := macDrive(good, map[string]bool{"disk0": true}); !ok || d.ID != "/dev/disk4" {
		t.Fatal(d, ok)
	}
	for name, f := range map[string]func(*macInfo){
		"internal":  func(i *macInfo) { i.Internal = true },
		"other bus": func(i *macInfo) { i.BusProtocol = "PCI-Express" },
		"partition": func(i *macInfo) { i.WholeDisk = false },
		"read only": func(i *macInfo) { i.WritableMedia = false },
		"virtual":   func(i *macInfo) { i.VirtualOrPhysical = "Virtual" },
		"large":     func(i *macInfo) { i.Size = 1e12 },
		"system":    func(i *macInfo) { i.DeviceIdentifier = "disk0" },
	} {
		i := good
		f(&i)
		if _, ok := macDrive(i, map[string]bool{"disk0": true}); ok {
			t.Error("offered", name)
		}
	}
	for in, want := range map[string]string{"disk4s2": "disk4", "/dev/disk12": "disk12", "disk3s1s1": "disk3", "": ""} {
		if got := wholeDisk(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestWindows(t *testing.T) {
	d := winDisk{Number: 2, FriendlyName: "Ultra", SerialNumber: " S1 ", Size: 31e9, BusType: "USB", Location: "Port 3", Letters: "E:"}
	all := []winDisk{d}
	for _, f := range []func(*winDisk){
		func(d *winDisk) { d.IsBoot = true }, func(d *winDisk) { d.IsSystem = true }, func(d *winDisk) { d.IsReadOnly = true },
		func(d *winDisk) { d.BusType = "NVMe" }, func(d *winDisk) { d.Size = 1e12 }, func(d *winDisk) { d.Size = 0 }} {
		x := d
		f(&x)
		all = append(all, x)
	}
	b, _ := json.Marshal(all)
	l, err := parseWin(b)
	if err != nil || len(l) != 1 || l[0].ID != `\\.\PhysicalDrive2` || l[0].Serial != "S1" {
		t.Fatal(l, err)
	}
	if l, err := parseWin(nil); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
}

func TestSwappedDriveIsNotTheSame(t *testing.T) {
	a := Drive{ID: "/dev/sda", Name: "Ultra", Serial: "S1", Size: 1, Port: "1-1"}
	for _, f := range []func(*Drive){func(d *Drive) { d.Serial = "S2" }, func(d *Drive) { d.Size = 2 }, func(d *Drive) { d.Port = "1-2" }, func(d *Drive) { d.Name = "x" }} {
		b := a
		f(&b)
		if a.Same(b) {
			t.Error("treated as the same", b)
		}
	}
	b := a
	b.Labels = "NEW"
	if !a.Same(b) {
		t.Error("a new label is not a new drive")
	}
}
