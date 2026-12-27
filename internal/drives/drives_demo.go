//go:build demo

package drives

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"examburner/internal/burn"
)

// The demo build cannot touch a real drive: its drives are files in a folder.
const DirEnv = "EXAM_BURNER_DEMO_DRIVES"

func List() ([]Drive, error) {
	list := []Drive{}
	files, err := filepath.Glob(filepath.Join(os.Getenv(DirEnv), "*.drive"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		st, err := os.Lstat(f)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		n := strings.TrimSuffix(filepath.Base(f), ".drive")
		list = append(list, Drive{ID: f, Name: "Pretend drive " + n, Serial: "DEMO-" + n, Size: st.Size(), Port: "demo-" + n})
	}
	return list, nil
}

type device struct {
	*os.File
	size int64
}

func (d device) Size() int64 { return d.size }

// A short pause makes the progress visible.
func (d device) WriteAt(b []byte, off int64) (int, error) {
	time.Sleep(60 * time.Millisecond)
	return d.File.WriteAt(b, off)
}

func Open(d Drive, _ bool) (burn.Device, error) {
	if filepath.Dir(d.ID) != filepath.Clean(os.Getenv(DirEnv)) {
		return nil, os.ErrPermission
	}
	f, err := os.OpenFile(d.ID, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return device{f, d.Size}, nil
}

func Trigger([]Drive) {}
func Finish(Drive)    {}
