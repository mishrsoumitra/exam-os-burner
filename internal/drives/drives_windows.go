//go:build windows && !demo

package drives

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"examburner/internal/burn"
)

func ps(script string) ([]byte, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	c := exec.Command(dir+`\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; "+script)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := c.Output()
	var x *exec.ExitError
	if errors.As(err, &x) {
		return nil, fmt.Errorf("Windows reported: %s", strings.TrimSpace(string(x.Stderr)))
	}
	return out, err
}

func List() ([]Drive, error) {
	out, err := ps(`$d=@(Get-Disk | Where-Object BusType -eq 'USB' | ForEach-Object { [pscustomobject]@{Number=$_.Number;FriendlyName=[string]$_.FriendlyName;SerialNumber=[string]$_.SerialNumber;Size=$_.Size;BusType=[string]$_.BusType;IsBoot=[bool]$_.IsBoot;IsSystem=[bool]$_.IsSystem;IsReadOnly=[bool]$_.IsReadOnly;Location=[string]$_.Location;Letters=(@($_ | Get-Partition -ErrorAction SilentlyContinue | Where-Object DriveLetter | ForEach-Object { "$($_.DriveLetter):" }) -join ', ')} }); if ($d.Count) { ConvertTo-Json -Compress -InputObject $d }`)
	if err != nil {
		return nil, err
	}
	return parseWin(out)
}

type device struct {
	*os.File
	size int64
}

func (d device) Size() int64 { return d.size }

// Open for writing removes every partition first. Windows blocks writes to a disk where
// they fall inside a mounted volume, and with no partitions there is none.
func Open(d Drive, write bool) (burn.Device, error) {
	var n int
	if _, err := fmt.Sscanf(d.ID, `\\.\PhysicalDrive%d`, &n); err != nil {
		return nil, errors.New("not a disk")
	}
	access := uint32(windows.GENERIC_READ)
	if write {
		access |= windows.GENERIC_WRITE
		if _, err := ps(fmt.Sprintf(`if ((Get-Disk -Number %d).PartitionStyle -ne 'RAW') { Clear-Disk -Number %d -RemoveData -RemoveOEM -Confirm:$false }`, n, n)); err != nil {
			return nil, err
		}
	}
	p, err := windows.UTF16PtrFromString(d.ID)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_NO_BUFFERING|windows.FILE_FLAG_WRITE_THROUGH, 0)
	if err != nil {
		return nil, err
	}
	var size int64
	var got uint32
	const getLengthInfo = 0x7405c // IOCTL_DISK_GET_LENGTH_INFO
	if err := windows.DeviceIoControl(h, getLengthInfo, nil, 0, (*byte)(unsafe.Pointer(&size)), 8, &got, nil); err != nil || size != d.Size {
		windows.CloseHandle(h)
		return nil, errors.New("the drive changed")
	}
	return device{os.NewFile(uintptr(h), d.ID), size}, nil
}

func Trigger([]Drive) {}

func Finish(Drive) { ps("Update-HostStorageCache") }
