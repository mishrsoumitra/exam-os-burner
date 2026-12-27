// Package ui is the app itself: a small page in the person's own browser,
// served only to this computer.
package ui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"examburner/internal/burn"
	"examburner/internal/cloud"
	"examburner/internal/config"
	"examburner/internal/drives"
	"examburner/internal/helper"
	"examburner/internal/release"
	"examburner/internal/student"
)

const (
	envelopeKey = "release/latest.json"
	// After this long a person signs in again before writing more drives.
	signInLasts = 12 * time.Hour
	idleExit    = 30 * time.Minute
)

//go:embed web
var web embed.FS

type App struct {
	cfg   *config.Config
	cloud *cloud.Client
	keys  []ed25519.PublicKey
	data  string // kept: log and highest release seen
	tmp   string // removed when the app ends: the image, which holds the Wi-Fi password
	host  string
	quit  chan struct{}
	once  sync.Once

	mu       sync.Mutex
	launch   string // works once
	token    string
	login    *cloud.Login
	person   *cloud.Person
	signedIn time.Time
	phase    string // signedout, working, ready, error
	message  string
	man      *release.Manifest
	envelope []byte
	image    string // set once the image is checked
	done     int64
	stop     context.CancelFunc
	burning  bool
	mode     string
	jobs     map[string]*job
	written  int
	students []student.Student // the staff's list, kept in memory only
	given    map[string]bool   // students who have a drive with this release
	seen     time.Time
}

type job struct {
	Drive drives.Drive `json:"drive"`
	helper.Event
	wanted string // the student chosen for this drive
}

func token() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func New(cfg *config.Config, dataDir string) (*App, error) {
	keys, err := release.ParseKeys(cfg.Keys)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	// Remove images that a crash left behind, but only those of dead copies.
	old, _ := filepath.Glob(filepath.Join(dataDir, "image-*"))
	for _, d := range old {
		if st, err := os.Stat(d); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.RemoveAll(d)
		}
	}
	tmp, err := os.MkdirTemp(dataDir, "image-*")
	if err != nil {
		return nil, err
	}
	return &App{cfg: cfg, cloud: cloud.New(cfg), keys: keys, data: dataDir, tmp: tmp, launch: token(),
		phase: "signedout", jobs: map[string]*job{}, quit: make(chan struct{}), seen: time.Now()}, nil
}

// Close deletes the image.
func (a *App) Close() { a.signOut(); os.RemoveAll(a.tmp) }

// Serve runs until the person quits. open receives the address to show.
func (a *App) Serve(open func(string)) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	a.host = l.Addr().String()
	srv := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(l)
	open(a.URL())
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-a.quit:
			time.Sleep(200 * time.Millisecond)
			return srv.Close()
		case <-t.C:
			a.mu.Lock()
			idle := !a.burning && time.Since(a.seen) > idleExit
			a.mu.Unlock()
			if idle {
				return srv.Close()
			}
		}
	}
}

func (a *App) URL() string { return "http://" + a.host + "/#" + a.launch }

func (a *App) Quit() { a.once.Do(func() { close(a.quit) }) }

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(sub))
	mux.HandleFunc("GET /callback", a.callback)
	mux.HandleFunc("POST /api/session", a.session)
	api := func(p string, f func(http.ResponseWriter, *http.Request) (any, error)) {
		mux.HandleFunc("POST /api/"+p, func(w http.ResponseWriter, r *http.Request) {
			a.mu.Lock()
			ok := a.token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(a.token)) == 1
			if ok {
				a.seen = time.Now()
			}
			a.mu.Unlock()
			if !ok {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			v, err := f(w, r)
			reply(w, v, err)
		})
	}
	api("state", func(http.ResponseWriter, *http.Request) (any, error) { return a.state(), nil })
	api("signin", func(_ http.ResponseWriter, r *http.Request) (any, error) { return a.signIn(r.Context()) })
	api("signout", func(http.ResponseWriter, *http.Request) (any, error) {
		if a.busy() {
			return nil, errors.New("wait until the drives are finished")
		}
		a.signOut()
		return nil, nil
	})
	api("drives", func(http.ResponseWriter, *http.Request) (any, error) { return drives.List() })
	api("start", a.start)
	api("students", a.loadStudents)
	api("roster", func(http.ResponseWriter, *http.Request) (any, error) { return a.roster(), nil })
	api("cancel", func(http.ResponseWriter, *http.Request) (any, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.stop != nil {
			a.stop()
		}
		return nil, nil
	})
	api("quit", func(http.ResponseWriter, *http.Request) (any, error) {
		if a.busy() {
			return nil, errors.New("wait until the drives are finished")
		}
		a.Quit()
		return nil, nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A web site could point its own name at 127.0.0.1; its Host gives it away.
		if r.Host != a.host {
			http.Error(w, "wrong host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		v = map[string]string{"error": err.Error()}
	}
	json.NewEncoder(w).Encode(v)
}

// session swaps the one-time value from the start address for the real token,
// so the address in the browser's history or process list is worth nothing.
func (a *App) session(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.launch == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Launch")), []byte(a.launch)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	a.launch, a.token = "", token()
	reply(w, map[string]string{"token": a.token}, nil)
}

func (a *App) busy() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.burning }

func (a *App) state() any {
	a.mu.Lock()
	defer a.mu.Unlock()
	js := []job{}
	for _, j := range a.jobs {
		js = append(js, *j)
	}
	s := map[string]any{"phase": a.phase, "message": a.message, "done": a.done, "burning": a.burning, "mode": a.mode,
		"jobs": js, "written": a.written, "demo": a.cfg.Demo, "log": a.logPath()}
	if a.person != nil {
		s["email"] = a.person.Email
	}
	if a.man != nil {
		s["release"] = a.man
	}
	if a.students != nil {
		s["students"] = map[string]int{"total": len(a.students), "done": a.withDrive()}
	}
	return s
}

func (a *App) withDrive() (n int) {
	for _, s := range a.students {
		if a.given[s[student.ID]] {
			n++
		}
	}
	return
}

type person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Done bool   `json:"done"`
}

// roster leaves out the other columns, because the page does not need them.
func (a *App) roster() []person {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := make([]person, len(a.students))
	for i, s := range a.students {
		l[i] = person{s[student.ID], s[student.Name], a.given[s[student.ID]]}
	}
	return l
}

// loadStudents takes the list as CSV text. An empty text removes the list.
func (a *App) loadStudents(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		CSV string `json:"csv"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&q); err != nil {
		return nil, errors.New("the list is too large or cannot be read")
	}
	var l []student.Student
	if q.CSV != "" {
		var err error
		if l, err = student.ParseCSV(strings.NewReader(q.CSV)); err != nil {
			return nil, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.phase != "ready" || a.burning {
		return nil, errors.New("wait until the drives are finished")
	}
	given, err := a.givenBefore(a.man.Release)
	if err != nil {
		return nil, err
	}
	a.students, a.given = l, given
	return nil, nil
}

// givenBefore reads the log, so that work goes on where it stopped after the
// app was closed. A new release starts from zero, since old drives lack it.
func (a *App) givenBefore(rel int64) (map[string]bool, error) {
	m := map[string]bool{}
	f, err := os.Open(a.logPath())
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := csv.NewReader(f)
	c.FieldsPerRecord = -1
	rows, err := c.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("the log %s is damaged: %w", a.logPath(), err)
	}
	for _, r := range rows {
		if len(r) > 12 && r[2] == helper.ModeWrite && r[3] == strconv.FormatInt(rel, 10) && r[10] == "done" && r[12] != "" {
			m[r[12]] = true
		}
	}
	return m, nil
}

func (a *App) signIn(ctx context.Context) (any, error) {
	if a.busy() {
		return nil, errors.New("wait until the drives are finished")
	}
	l, err := a.cloud.Begin(ctx, "http://"+a.host+"/callback")
	if err != nil {
		return nil, err
	}
	a.signOut()
	a.mu.Lock()
	a.login = l
	a.mu.Unlock()
	return map[string]string{"url": l.URL}, nil
}

func (a *App) signOut() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		a.stop()
	}
	a.students, a.given = nil, nil
	a.person, a.man, a.envelope, a.login, a.stop = nil, nil, nil, nil, nil
	a.phase, a.message, a.done, a.jobs = "signedout", "", 0, map[string]*job{}
	if a.image != "" {
		os.Remove(a.image)
		a.image = ""
	}
}

func (a *App) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.mu.Lock()
	l := a.login
	ok := l != nil && subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.State)) == 1
	var ctx context.Context
	if ok {
		a.login = nil // one use
		ctx, a.stop = context.WithCancel(context.Background())
		a.phase, a.message = "working", "Signing in"
	}
	a.mu.Unlock()
	if ok {
		go func() {
			if err := a.prepare(ctx, l, q.Get("code"), q.Get("error")); err != nil && ctx.Err() == nil {
				a.mu.Lock()
				a.phase, a.message = "error", err.Error()
				a.mu.Unlock()
			}
		}()
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// prepare signs in, then fetches and checks the current image.
func (a *App) prepare(ctx context.Context, l *cloud.Login, code, denied string) error {
	if code == "" {
		return fmt.Errorf("the sign-in was not completed (%.40s)", denied)
	}
	s, err := a.cloud.Finish(ctx, l, code)
	if err != nil {
		return err
	}
	raw, err := s.Small(ctx, envelopeKey, release.MaxEnvelope)
	if err != nil {
		return fmt.Errorf("could not read the release description: %w", err)
	}
	m, err := release.Verify(raw, a.keys, time.Now())
	if err != nil {
		return err
	}
	if top := a.highest(); m.Release < top {
		return fmt.Errorf("the storage offers release %d, but this computer has already seen release %d. Ask your administrator before going on", m.Release, top)
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		return ctx.Err()
	}
	a.person, a.man, a.message = &s.Person, m, "Downloading the image"
	a.mu.Unlock()

	// Each sign-in has its own file, so one that was stopped cannot disturb the next.
	f, err := os.CreateTemp(a.tmp, "exam-os-*.iso")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		f.Close() // first, because Windows does not delete an open file
		if !keep {
			os.Remove(f.Name())
		}
	}()
	if err := s.Download(ctx, m.File, m.Size, f, func(n int64) {
		a.mu.Lock()
		a.done = n
		a.mu.Unlock()
	}); err != nil {
		return fmt.Errorf("could not download the image: %w", err)
	}
	a.mu.Lock()
	a.message = "Checking the image"
	a.mu.Unlock()
	if err := burn.Hash(ctx, f, m.Size, m.SHA256); err != nil {
		return err
	}
	if err := a.remember(m.Release); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	keep, a.image = true, f.Name()
	a.envelope, a.signedIn, a.phase, a.message = raw, time.Now(), "ready", ""
	return nil
}

func (a *App) highest() int64 {
	b, _ := os.ReadFile(filepath.Join(a.data, "highest-release"))
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (a *App) remember(n int64) error {
	if n <= a.highest() {
		return nil
	}
	return os.WriteFile(filepath.Join(a.data, "highest-release"), []byte(strconv.FormatInt(n, 10)), 0o600)
}

func (a *App) start(_ http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Mode   string `json:"mode"`
		Drives []struct {
			drives.Drive
			StudentID string `json:"student_id"`
		} `json:"drives"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(&q); err != nil {
		return nil, err
	}
	if len(q.Drives) == 0 {
		return nil, errors.New("choose at least one drive")
	}
	if q.Mode != helper.ModeWrite && q.Mode != helper.ModeCheck {
		return nil, errors.New("unknown mode")
	}
	for _, d := range q.Drives {
		if _, err := drives.Find(d.Drive); err != nil {
			return nil, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.phase != "ready" || a.burning {
		return nil, errors.New("not ready yet")
	}
	if time.Since(a.signedIn) > signInLasts {
		return nil, errors.New("your sign-in has ended; sign in again")
	}
	var targets []helper.Target
	used := map[string]bool{}
	for _, d := range q.Drives {
		t := helper.Target{Drive: d.Drive}
		if q.Mode == helper.ModeWrite && (a.students != nil || d.StudentID != "") {
			i := slices.IndexFunc(a.students, func(s student.Student) bool { return s[student.ID] == d.StudentID })
			if i < 0 {
				return nil, fmt.Errorf("the drive on port %s has no student from the list; choose one, or remove the list to write drives without students", d.Port)
			}
			if used[d.StudentID] {
				return nil, fmt.Errorf("student %s was chosen for two drives", d.StudentID)
			}
			used[d.StudentID], t.Student = true, a.students[i]
		}
		targets = append(targets, t)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.burning, a.stop, a.mode, a.jobs = true, cancel, q.Mode, map[string]*job{}
	for _, t := range targets {
		a.jobs[t.ID] = &job{Drive: t.Drive, Event: helper.Event{Stage: "waiting"}, wanted: t.Student[student.ID]}
	}
	go a.run(ctx, cancel, helper.Job{Mode: q.Mode, Envelope: a.envelope, Image: a.image, Drives: targets}, *a.person, a.man)
	return nil, nil
}

func (a *App) run(ctx context.Context, cancel context.CancelFunc, j helper.Job, p cloud.Person, m *release.Manifest) {
	defer cancel()
	var ds []drives.Drive
	for _, t := range j.Drives {
		ds = append(ds, t.Drive)
	}
	drives.Trigger(ds)
	var whole string
	err := helper.Start(ctx, a.tmp, j, func(e helper.Event) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if e.Drive == "" {
			whole = e.Error
		} else if x := a.jobs[e.Drive]; x != nil {
			x.Event = e
		}
	})
	if err != nil && whole == "" {
		whole = err.Error()
	}
	if ctx.Err() != nil {
		whole = "stopped"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.burning, a.stop, a.message = false, nil, ""
	for _, x := range a.jobs {
		if j.Mode == helper.ModeWrite && x.Stage == "done" && x.StudentID != x.wanted {
			x.Event = helper.Event{Drive: x.Drive.ID, Stage: "failed", Error: "the drive holds another student's details"}
		}
		if x.Stage != "done" && x.Stage != "failed" {
			x.Event = helper.Event{Drive: x.Drive.ID, Stage: "failed", Error: whole}
		}
		if x.Stage == "done" && j.Mode == helper.ModeWrite {
			a.written++
			if x.StudentID != "" {
				a.given[x.StudentID] = true
			}
		}
	}
	if err := a.log(j.Mode, p, m); err != nil {
		a.message = "The log could not be written: " + err.Error()
	}
}

func (a *App) logPath() string { return filepath.Join(a.data, "drives.csv") }

// cell stops a drive's name from being run as a formula by a spreadsheet.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (a *App) log(mode string, p cloud.Person, m *release.Manifest) error {
	f, err := os.OpenFile(a.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		w.Write([]string{"time", "person", "action", "release", "version", "sha256", "drive", "serial", "port", "bytes", "result", "error", "student_id"})
	}
	for _, x := range a.jobs {
		who := x.StudentID // no formula can start here, see the student package
		if who == "" {
			who = x.wanted
		}
		w.Write([]string{time.Now().Format(time.RFC3339), cell(p.Email), mode, strconv.FormatInt(m.Release, 10), cell(m.Version), m.SHA256,
			cell(x.Drive.Name), cell(x.Drive.Serial), cell(x.Drive.Port), strconv.FormatInt(x.Drive.Size, 10), x.Stage, cell(x.Error), who})
	}
	w.Flush()
	return w.Error()
}
