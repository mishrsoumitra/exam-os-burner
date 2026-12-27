package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)

func good() Manifest {
	return Manifest{Product: Product, Release: 3, Version: "v", File: "images/a.iso", Size: 2 << 20, SHA256: strings.Repeat("ab", 32), Created: now, Expires: now.Add(time.Hour)}
}

func key(b byte) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, 32)) }

func pub(b byte) ed25519.PublicKey { return key(b).Public().(ed25519.PublicKey) }

func TestVerify(t *testing.T) {
	raw, err := Sign(good(), key(1))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Verify(raw, []ed25519.PublicKey{pub(2), pub(1)}, now); err != nil || m.Release != 3 {
		t.Fatal(m, err)
	}
	if _, err := Verify(raw, []ed25519.PublicKey{pub(2)}, now); err == nil {
		t.Fatal("accepted an unknown key")
	}
	if _, err := Verify(raw, []ed25519.PublicKey{pub(1)}, now.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatal("accepted an expired release", err)
	}
	var e Envelope
	json.Unmarshal(raw, &e)
	for name, change := range map[string]func(*Envelope){
		"changed payload": func(e *Envelope) {
			e.Payload = bytes.Replace(e.Payload, []byte(`"release":3`), []byte(`"release":9`), 1)
		},
		"no signature":    func(e *Envelope) { e.Signatures = nil },
		"borrowed key id": func(e *Envelope) { e.Signatures[0].Sig = ed25519.Sign(key(2), e.Payload) },
		"no context":      func(e *Envelope) { e.Signatures[0].Sig = ed25519.Sign(key(1), e.Payload) },
	} {
		c := Envelope{bytes.Clone(e.Payload), append([]Signature{}, e.Signatures...)}
		change(&c)
		b, _ := json.Marshal(c)
		if _, err := Verify(b, []ed25519.PublicKey{pub(1)}, now); err == nil {
			t.Error("accepted:", name)
		}
	}
	if _, err := Verify(bytes.Repeat([]byte(" "), MaxEnvelope+1), []ed25519.PublicKey{pub(1)}, now); err == nil {
		t.Error("accepted a huge description")
	}
}

func TestRefusesBadContent(t *testing.T) {
	for name, change := range map[string]func(*Manifest){
		"product": func(m *Manifest) { m.Product = "other" },
		"release": func(m *Manifest) { m.Release = 0 },
		"path":    func(m *Manifest) { m.File = "images/../x" },
		"size":    func(m *Manifest) { m.Size = -1 },
		"hash":    func(m *Manifest) { m.SHA256 = "abcd" },
		"expiry":  func(m *Manifest) { m.Expires = time.Time{} },
	} {
		m := good()
		change(&m)
		if _, err := Sign(m, key(1)); err == nil {
			t.Error("accepted bad", name)
		}
	}
}

func TestParseKeys(t *testing.T) {
	for _, k := range [][]string{nil, {"x"}, {"AAAA"}} {
		if _, err := ParseKeys(k); err == nil {
			t.Error("accepted", k)
		}
	}
}
