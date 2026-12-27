// Package release defines the signed description of an exam image.
//
// The storage is not trusted. Whoever controls it can replace every file, so
// the app only believes a description signed with a key whose public half was
// compiled into the app.
package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	Product = "exam-os"
	// MaxEnvelope bounds what is read from the storage before any check.
	MaxEnvelope = 64 << 10
	// MaxImage bounds the image size that a description may announce.
	MaxImage = 32 << 30
	// The prefix keeps a signature made here from being valid anywhere else.
	sigContext = "exam-burner release v1\n"
)

type Manifest struct {
	Product string    `json:"product"`
	Release int64     `json:"release"` // always goes up; used to refuse older images
	Version string    `json:"version"` // for people
	File    string    `json:"file"`    // object key in the storage
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type Signature struct {
	KeyID string `json:"key_id"`
	Sig   []byte `json:"sig"`
}

type Envelope struct {
	Payload    []byte      `json:"payload"`
	Signatures []Signature `json:"signatures"`
}

var fileRE = regexp.MustCompile(`^images/[A-Za-z0-9._-]{1,200}$`)

func KeyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

func ParseKeys(b64 []string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, s := range b64 {
		k, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("not an Ed25519 public key: %q", s)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, errors.New("no trusted signing key is built into this app")
	}
	return keys, nil
}

func (m *Manifest) validate() error {
	sum, err := hex.DecodeString(m.SHA256)
	switch {
	case m.Product != Product:
		return fmt.Errorf("this describes %q, not %q", m.Product, Product)
	case m.Release < 1:
		return errors.New("the release number must be 1 or more")
	case !fileRE.MatchString(m.File):
		return fmt.Errorf("unexpected file name %q", m.File)
	case m.Size < 1<<20 || m.Size > MaxImage:
		return fmt.Errorf("unexpected image size %d", m.Size)
	case err != nil || len(sum) != sha256.Size:
		return errors.New("bad SHA-256 value")
	case m.Expires.IsZero():
		return errors.New("no expiry date")
	}
	return nil
}

func Sign(m Manifest, key ed25519.PrivateKey) ([]byte, error) {
	if err := m.validate(); err != nil {
		return nil, err
	}
	p, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(key, append([]byte(sigContext), p...))
	return json.MarshalIndent(Envelope{Payload: p, Signatures: []Signature{{KeyID(key.Public().(ed25519.PublicKey)), sig}}}, "", "  ")
}

// Verify checks the signature first and only then reads the content.
func Verify(raw []byte, trusted []ed25519.PublicKey, now time.Time) (*Manifest, error) {
	if len(raw) > MaxEnvelope {
		return nil, errors.New("the release description is too large")
	}
	var e Envelope
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, errors.New("the release description is damaged")
	}
	msg := append([]byte(sigContext), e.Payload...)
	ok := false
	for _, s := range e.Signatures {
		for _, k := range trusted {
			if s.KeyID == KeyID(k) && ed25519.Verify(k, msg, s.Sig) {
				ok = true
			}
		}
	}
	if !ok {
		return nil, errors.New("the release description is not signed by your team's key")
	}
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(e.Payload))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return nil, fmt.Errorf("the signed release description cannot be read: %w", err)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	if !now.Before(m.Expires) {
		return nil, fmt.Errorf("release %d expired on %s; publish a new one, or check this computer's clock", m.Release, m.Expires.Format("2 January 2006"))
	}
	return &m, nil
}
