//go:build demo

package ui

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"examburner/internal/drives"
	"examburner/internal/helper"
	"examburner/internal/release"
	"examburner/internal/standin"
)

var signer = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))

func pubKey(k ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
}

// The app starts its own program file as the writer, which here is the test.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "write-helper" {
		if err := helper.Run(os.Args[2], []string{pubKey(signer)}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type rig struct {
	t     *testing.T
	s     *standin.Server
	a     *App
	data  string
	dir   string
	token string
	img   []byte
}

func setup(t *testing.T, n int) *rig {
	r := &rig{t: t, s: standin.New(), data: t.TempDir(), dir: t.TempDir()}
	t.Cleanup(r.s.Close)
	t.Setenv(drives.DirEnv, r.dir)
	for i := range n {
		os.WriteFile(filepath.Join(r.dir, fmt.Sprintf("%d.drive", i)), bytes.Repeat([]byte{0xEE}, 20<<20), 0o600)
	}
	r.img = make([]byte, 9<<20+2048)
	mrand.New(mrand.NewSource(2)).Read(r.img)
	r.publish(1, signer, time.Hour, nil)
	r.launch()
	return r
}

func (r *rig) publish(n int64, k ed25519.PrivateKey, valid time.Duration, change func([]byte) []byte) {
	sum := sha256.Sum256(r.img)
	env, err := release.Sign(release.Manifest{Product: release.Product, Release: n, Version: "t", File: "images/t.iso", Size: int64(len(r.img)), SHA256: hex.EncodeToString(sum[:]), Expires: time.Now().Add(valid)}, k)
	if err != nil {
		r.t.Fatal(err)
	}
	b := bytes.Clone(r.img)
	if change != nil {
		b = change(b)
	}
	r.s.Put("release/latest.json", env)
	r.s.Put("images/t.iso", b)
}

// launch starts a fresh copy of the app that keeps the saved data.
func (r *rig) launch() {
	a, err := New(r.s.Config(pubKey(signer)), r.data)
	if err != nil {
		r.t.Fatal(err)
	}
	opened := make(chan string, 1)
	ended := make(chan struct{})
	go func() { a.Serve(func(u string) { opened <- u }); close(ended) }()
	u, _ := url.Parse(<-opened)
	r.a = a
	r.t.Cleanup(func() { a.Quit(); <-ended; a.Close() })
	q, _ := http.NewRequest("POST", "http://"+a.host+"/api/session", nil)
	q.Header.Set("X-Launch", u.Fragment)
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var v struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&v)
	r.token = v.Token
	if again, _ := http.DefaultClient.Do(q); again.StatusCode != 403 {
		r.t.Fatal("the start address worked twice")
	}
}

func (r *rig) api(path string, body, out any) error {
	b, _ := json.Marshal(body)
	q, _ := http.NewRequest("POST", "http://"+r.a.host+"/api/"+path, bytes.NewReader(b))
	q.Header.Set("X-Token", r.token)
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%d %s", resp.StatusCode, b)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// images lists the image files that the app holds on this computer.
func (r *rig) images() []string {
	l, _ := filepath.Glob(filepath.Join(r.a.tmp, "*.iso"))
	return l
}

type view struct {
	Phase, Message, Email string
	Burning               bool
	Written               int
	Jobs                  []struct {
		Drive        drives.Drive
		Stage, Error string
	}
}

func (r *rig) wait(what string, ok func(view) bool) view {
	r.t.Helper()
	var v view
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		v = view{}
		if err := r.api("state", nil, &v); err != nil {
			r.t.Fatal(err)
		}
		if ok(v) {
			return v
		}
	}
	r.t.Fatalf("waited too long for %s: %+v", what, v)
	return v
}

// signIn goes through the browser part as person n and waits for the outcome.
func (r *rig) signIn(n int) view {
	r.t.Helper()
	var v struct{ URL string }
	if err := r.api("signin", nil, &v); err != nil {
		r.t.Fatal(err)
	}
	resp, err := http.Get(v.URL + "&pick=" + r.s.Users[n].Sub)
	if err != nil {
		r.t.Fatal(err)
	}
	resp.Body.Close()
	return r.wait("sign-in", func(v view) bool { return v.Phase == "ready" || v.Phase == "error" })
}

func (r *rig) list() (l []drives.Drive) {
	if err := r.api("drives", nil, &l); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *rig) start(mode string, l []drives.Drive) view {
	r.t.Helper()
	if err := r.api("start", map[string]any{"mode": mode, "drives": l}, nil); err != nil {
		r.t.Fatal(err)
	}
	return r.wait("drives", func(v view) bool { return !v.Burning })
}

func (r *rig) drive(i int) []byte {
	b, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("%d.drive", i)))
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

func TestWriteSeveralDrives(t *testing.T) {
	r := setup(t, 8)
	if v := r.signIn(0); v.Phase != "ready" || v.Email != "asha@example.org" {
		t.Fatalf("%+v", v)
	}
	l := r.list()
	if len(l) != 8 {
		t.Fatal(l)
	}
	if v := r.start("write", l[:7]); v.Written != 7 {
		t.Fatalf("%+v", v)
	}
	for i := range 7 {
		if !bytes.Equal(r.drive(i)[:len(r.img)], r.img) {
			t.Error("drive", i, "differs")
		}
	}
	if !bytes.Equal(r.drive(7), bytes.Repeat([]byte{0xEE}, 20<<20)) {
		t.Error("a drive that was not chosen was changed")
	}
	v := r.start("check", l)
	bad := 0
	for _, j := range v.Jobs {
		if j.Stage != "done" {
			bad++
		}
	}
	if bad != 1 {
		t.Fatalf("check mode: %+v", v)
	}
	log, _ := os.ReadFile(filepath.Join(r.data, "drives.csv"))
	if n := strings.Count(string(log), "\n"); n != 1+7+8 || !strings.Contains(string(log), "asha@example.org,write,1,") {
		t.Error("log:", n, string(log))
	}
	if len(r.images()) != 1 {
		t.Error("images:", r.images())
	}
	if err := r.api("signout", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.images()) != 0 {
		t.Error("the image is still there after signing out")
	}
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		name, want string
		person     int
		change     func(*rig)
	}{
		{"person not on the list", "100000000000000000002", 1, nil},
		{"account outside the company", "use your example.org account", 2, nil},
		{"image changed in the storage", "signed checksum", 0, func(r *rig) { r.publish(1, signer, time.Hour, func(b []byte) []byte { b[5<<20] ^= 1; return b }) }},
		{"image cut short", "download", 0, func(r *rig) { r.publish(1, signer, time.Hour, func(b []byte) []byte { return b[:5<<20] }) }},
		{"signed with another key", "not signed by your team's key", 0, func(r *rig) {
			r.publish(1, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, 32)), time.Hour, nil)
		}},
		{"expired", "expired", 0, func(r *rig) { r.publish(1, signer, -time.Minute, nil) }},
		{"huge description", "too large", 0, func(r *rig) { r.s.Put("release/latest.json", make([]byte, release.MaxEnvelope+1)) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := setup(t, 1)
			if c.change != nil {
				c.change(r)
			}
			v := r.signIn(c.person)
			if v.Phase != "error" || !strings.Contains(v.Message, c.want) {
				t.Fatalf("%+v", v)
			}
			if r.api("start", map[string]any{"mode": "write", "drives": r.list()}, nil) == nil {
				t.Error("writing was possible")
			}
			if len(r.images()) != 0 {
				t.Error("a refused image was kept")
			}
		})
	}
}

func TestOlderReleaseIsRefusedAfterRestart(t *testing.T) {
	r := setup(t, 1)
	r.publish(5, signer, time.Hour, nil)
	if v := r.signIn(0); v.Phase != "ready" {
		t.Fatalf("%+v", v)
	}
	r.publish(4, signer, time.Hour, nil)
	r.launch()
	if v := r.signIn(0); v.Phase != "error" || !strings.Contains(v.Message, "already seen release 5") {
		t.Fatalf("%+v", v)
	}
}

func TestDroppedDownloadResumes(t *testing.T) {
	r := setup(t, 1)
	r.s.Cut = 2
	if v := r.signIn(0); v.Phase != "ready" {
		t.Fatalf("%+v", v)
	}
	if r.s.Gets != 4 { // description, then three parts of the image
		t.Error("requests:", r.s.Gets)
	}
}

func TestImageSwappedOnDiskErasesNothing(t *testing.T) {
	r := setup(t, 1)
	r.signIn(0)
	b := bytes.Clone(r.img)
	b[100] ^= 1
	os.WriteFile(r.images()[0], b, 0o600)
	v := r.start("write", r.list())
	if v.Written != 0 || v.Jobs[0].Stage != "failed" || !strings.Contains(v.Jobs[0].Error, "signed checksum") {
		t.Fatalf("%+v", v)
	}
	if r.drive(0)[0] != 0xEE {
		t.Error("the drive was erased for a bad image")
	}
}

func TestSwappedDriveIsRefused(t *testing.T) {
	r := setup(t, 1)
	r.signIn(0)
	l := r.list()
	l[0].Serial = "another"
	if r.api("start", map[string]any{"mode": "write", "drives": l}, nil) == nil {
		t.Fatal("wrote to a drive that was not the chosen one")
	}
}

func TestStop(t *testing.T) {
	r := setup(t, 1)
	r.signIn(0)
	if err := r.api("start", map[string]any{"mode": "write", "drives": r.list()}, nil); err != nil {
		t.Fatal(err)
	}
	r.wait("writing", func(v view) bool { return len(v.Jobs) == 1 && v.Jobs[0].Stage == "writing" })
	if r.api("signout", nil, nil) == nil {
		t.Error("signed out while writing")
	}
	r.api("cancel", nil, nil)
	v := r.wait("the stop", func(v view) bool { return !v.Burning })
	if v.Written != 0 || v.Jobs[0].Error != "stopped" {
		t.Fatalf("%+v", v)
	}
	if !bytes.Equal(r.drive(0)[:4<<20], make([]byte, 4<<20)) {
		t.Error("a stopped drive can still start a PC")
	}
}

func TestOtherProgramsAndSitesAreKeptOut(t *testing.T) {
	r := setup(t, 1)
	base := "http://" + r.a.host
	for name, q := range map[string]func() *http.Request{
		"no token": func() *http.Request { q, _ := http.NewRequest("POST", base+"/api/state", nil); return q },
		"other host name": func() *http.Request {
			q, _ := http.NewRequest("POST", base+"/api/state", nil)
			q.Header.Set("X-Token", r.token)
			q.Host = "evil.example"
			return q
		},
		"bad start value": func() *http.Request { q, _ := http.NewRequest("POST", base+"/api/session", nil); return q },
	} {
		resp, err := http.DefaultClient.Do(q())
		if err != nil || resp.StatusCode != 403 {
			t.Error(name, resp.StatusCode, err)
		}
	}
	var v struct{ URL string }
	r.api("signin", nil, &v)
	http.Get(base + "/callback?code=x&state=guess")
	time.Sleep(100 * time.Millisecond)
	var s view
	r.api("state", nil, &s)
	if s.Phase != "signedout" {
		t.Error("a forged callback was taken:", s.Phase)
	}
}

func TestSigningOutDuringDownloadLeavesNoImage(t *testing.T) {
	r := setup(t, 1)
	r.s.Cut = 100 // keeps the download going until it is stopped
	var v struct{ URL string }
	r.api("signin", nil, &v)
	resp, err := http.Get(v.URL + "&pick=" + r.s.Users[0].Sub)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	r.wait("the download", func(v view) bool { return len(r.images()) == 1 })
	if err := r.api("signout", nil, nil); err != nil {
		t.Fatal(err)
	}
	r.wait("the clean-up", func(v view) bool { return v.Phase == "signedout" && len(r.images()) == 0 })
	r.s.Mu.Lock()
	r.s.Cut = 0
	r.s.Mu.Unlock()
	if v := r.signIn(0); v.Phase != "ready" || len(r.images()) != 1 {
		t.Fatalf("%+v %v", v, r.images())
	}
}
