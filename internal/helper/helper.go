// Package helper runs the only part that needs administrator rights.
//
// The app itself runs as the normal user. For writing it starts a second copy
// with administrator rights, which trusts nothing from the first one: it checks
// the signature and the image again and looks up the drives itself.
package helper

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"examburner/internal/burn"
	"examburner/internal/drives"
	"examburner/internal/release"
	"examburner/internal/student"
)

const (
	ModeWrite = "write"
	ModeCheck = "check"
)

// Target is one drive and the student whose details go on it, if any.
type Target struct {
	drives.Drive
	Student student.Student `json:"student,omitempty"`
}

type Job struct {
	Mode     string   `json:"mode"`
	Envelope []byte   `json:"envelope"` // the signed release description
	Image    string   `json:"image"`
	Drives   []Target `json:"drives"`
	Port     int      `json:"port"`
	Token    string   `json:"token"`
}

// Event reports on one drive, or on the whole job when Drive is empty.
type Event struct {
	Drive string `json:"drive,omitempty"`
	Stage string `json:"stage"` // preparing, writing, checking, done, failed
	Done  int64  `json:"done,omitempty"`
	Total int64  `json:"total,omitempty"`
	Error string `json:"error,omitempty"`
	// Who the drive is for, sent when it is done.
	StudentID   string `json:"student_id,omitempty"`
	StudentName string `json:"student_name,omitempty"`
}

// Start runs the job and calls on for each event. It returns when the helper
// has ended. Cancelling ctx stops the helper.
func Start(ctx context.Context, dir string, j Job, on func(Event)) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	t := make([]byte, 32)
	rand.Read(t)
	j.Token, j.Port = hex.EncodeToString(t), l.Addr().(*net.TCPAddr).Port
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "job-*.json") // readable by this user only
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	exited := make(chan error, 1)
	go func() { exited <- elevate(exe, f.Name()) }()
	conns := make(chan net.Conn)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				// Another program on this computer may connect; only the token counts.
				c.SetReadDeadline(time.Now().Add(5 * time.Second))
				got := make([]byte, len(j.Token))
				if _, err := readFull(c, got); err != nil || subtle.ConstantTimeCompare(got, []byte(j.Token)) != 1 {
					c.Close()
					return
				}
				c.SetReadDeadline(time.Time{})
				select {
				case conns <- c:
				case <-quit:
					c.Close()
				}
			}()
		}
	}()

	var c net.Conn
	select {
	case c = <-conns:
	case err := <-exited:
		exited <- err
		select { // a very short job may have ended while its connection was being taken in
		case c = <-conns:
		case <-time.After(time.Second):
			if err == nil {
				err = errors.New("the writer stopped before it began")
			}
			return fmt.Errorf("administrator permission was not given, or the writer could not start: %w", err)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() }) // the helper sees this and stops
	defer stop()
	finished := false
	s := bufio.NewScanner(c)
	for s.Scan() {
		var e Event
		if json.Unmarshal(s.Bytes(), &e) != nil {
			continue
		}
		if e.Drive == "" && e.Stage == "done" {
			finished = true
			continue
		}
		on(e)
	}
	err = <-exited
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !finished {
		return fmt.Errorf("the writer stopped unexpectedly: %v", err)
	}
	return nil
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := c.Read(b[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// Run is the privileged side.
func Run(jobPath string, keys []string) error {
	b, err := os.ReadFile(jobPath)
	if err != nil {
		return errors.New("cannot read the job")
	}
	var j Job
	if json.Unmarshal(b, &j) != nil {
		return errors.New("cannot read the job")
	}
	c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", j.Port))
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.Write([]byte(j.Token)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // the app never writes, so any return means that it is gone
		c.Read(make([]byte, 1))
		cancel()
	}()
	var mu sync.Mutex
	enc := json.NewEncoder(c)
	send := func(e Event) { mu.Lock(); enc.Encode(e); mu.Unlock() }

	if err := run(ctx, j, keys, send); err != nil {
		send(Event{Stage: "failed", Error: err.Error()})
	}
	send(Event{Stage: "done"})
	return nil
}

func run(ctx context.Context, j Job, keys []string, send func(Event)) error {
	if j.Mode != ModeWrite && j.Mode != ModeCheck {
		return errors.New("unknown mode")
	}
	pub, err := release.ParseKeys(keys)
	if err != nil {
		return err
	}
	m, err := release.Verify(j.Envelope, pub, time.Now())
	if err != nil {
		return err
	}
	var img *os.File
	if j.Mode == ModeWrite {
		if img, err = openImage(j.Image, m.Size); err != nil {
			return err
		}
		defer img.Close()
		// A damaged file is found here, before any drive is erased.
		if err := burn.Hash(ctx, img, m.Size, m.SHA256); err != nil {
			return err
		}
	}
	extra := map[string][]byte{}
	for _, d := range j.Drives { // all of them before any drive is erased
		if extra[d.ID], err = d.Student.Block(); err != nil {
			return err
		}
	}
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, d := range j.Drives {
		if seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			who, err := one(ctx, j.Mode, m, img, d.Drive, extra[d.ID], send)
			if err != nil {
				msg := err.Error()
				if ctx.Err() != nil {
					msg = "stopped"
				}
				send(Event{Drive: d.ID, Stage: "failed", Error: msg})
				return
			}
			send(Event{Drive: d.ID, Stage: "done", StudentID: who[student.ID], StudentName: who[student.Name]})
		}()
	}
	wg.Wait()
	return nil
}

func one(ctx context.Context, mode string, m *release.Manifest, img *os.File, want drives.Drive, extra []byte, send func(Event)) (student.Student, error) {
	send(Event{Drive: want.ID, Stage: "preparing"})
	d, err := drives.Find(want)
	if err != nil {
		return nil, err
	}
	dev, err := drives.Open(d, mode == ModeWrite)
	if err != nil {
		return nil, err
	}
	last := time.Time{}
	progress := func(stage string, done, total int64) {
		if now := time.Now(); done == total || now.Sub(last) > 300*time.Millisecond {
			last = now
			send(Event{Drive: d.ID, Stage: stage, Done: done, Total: total})
		}
	}
	if mode == ModeCheck {
		err = burn.Check(ctx, m.Size, m.SHA256, dev, progress)
	} else {
		err = burn.Write(ctx, img, m.Size, m.SHA256, extra, dev, progress)
	}
	// Read from the drive in both modes, so the app shows what is really there.
	var who student.Student
	if err == nil {
		var b []byte
		if b, err = burn.ReadExtra(dev, student.BlockSize); err == nil {
			who, err = student.Parse(b)
		}
	}
	if cerr := dev.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		drives.Finish(d)
	}
	return who, err
}

func openImage(path string, size int64) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !filepath.IsAbs(path) {
		return nil, errors.New("the image file is missing")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("the image file cannot be read")
	}
	if now, err := f.Stat(); err != nil || !os.SameFile(st, now) || now.Size() != size {
		f.Close()
		return nil, errors.New("the image file does not have the signed size")
	}
	return f, nil
}
