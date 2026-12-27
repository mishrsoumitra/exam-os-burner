package burn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/rand"
	"testing"
	"unsafe"
)

type mem struct {
	b       []byte
	writes  int
	onWrite func(m *mem, off int64) error
	onRead  func(b []byte, off int64)
}

func (m *mem) Size() int64  { return int64(len(m.b)) }
func (m *mem) Sync() error  { return nil }
func (m *mem) Close() error { return nil }
func (m *mem) check(b []byte, off int64) {
	if off%align != 0 || len(b)%align != 0 || uintptr(unsafe.Pointer(&b[0]))%align != 0 {
		panic("unaligned access")
	}
}
func (m *mem) WriteAt(b []byte, off int64) (int, error) {
	m.check(b, off)
	m.writes++
	if m.onWrite != nil {
		if err := m.onWrite(m, off); err != nil {
			return 0, err
		}
	}
	return copy(m.b[off:], b), nil
}
func (m *mem) ReadAt(b []byte, off int64) (int, error) {
	m.check(b, off)
	n := copy(b, m.b[off:])
	if m.onRead != nil {
		m.onRead(b, off)
	}
	return n, nil
}

func image(n int) ([]byte, string) {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	h := sha256.Sum256(b)
	return b, hex.EncodeToString(h[:])
}

func used(n int) *mem { return &mem{b: bytes.Repeat([]byte{0xEE}, n)} }

var extra = []byte("who this drive is for")

func nop(string, int64, int64) {}

func startsEmpty(m *mem) bool { return bytes.Equal(m.b[:Block], make([]byte, Block)) }

func TestWrite(t *testing.T) {
	for _, n := range []int{Block, Block + 2048, 2*Block + 1, 3*Block - 512, 3 * Block} {
		img, sum := image(n)
		m := used(16 << 20)
		if err := Write(context.Background(), bytes.NewReader(img), int64(n), sum, extra, m, nop); err != nil {
			t.Fatal(n, err)
		}
		if !bytes.Equal(m.b[:n], img) {
			t.Fatal(n, "the drive differs from the image")
		}
		if end := m.b[len(m.b)-tail:]; !bytes.HasPrefix(end, extra) || !bytes.Equal(end[len(extra):], make([]byte, tail-len(extra))) {
			t.Fatal(n, "the last MiB is wrong")
		}
		if err := Check(context.Background(), int64(n), sum, m, nop); err != nil {
			t.Fatal(n, err)
		}
		m.b[n-1] ^= 1
		if Check(context.Background(), int64(n), sum, m, nop) == nil {
			t.Fatal(n, "check missed a changed byte")
		}
	}
}

func TestExactFit(t *testing.T) {
	img, sum := image(2 * Block)
	m := used(2*Block + tail + 512) // not a multiple of 4096, as on some drives
	if err := Write(context.Background(), bytes.NewReader(img), int64(len(img)), sum, extra, m, nop); err != nil || !bytes.Equal(m.b[:len(img)], img) || !bytes.HasPrefix(m.b[2*Block:], extra) {
		t.Fatal(err)
	}
}

func TestTooSmallIsNotErased(t *testing.T) {
	img, sum := image(3 * Block)
	m := used(3*Block + tail - align)
	if Write(context.Background(), bytes.NewReader(img), int64(len(img)), sum, extra, m, nop) == nil || m.writes != 0 {
		t.Fatal("wrote to a drive that is too small")
	}
}

// Each of these must fail and leave a drive that cannot start a PC.
func TestFailuresLeaveNoBootableDrive(t *testing.T) {
	img, sum := image(3 * Block)
	other, _ := image(3 * Block)
	other[2*Block] ^= 1
	ctx, cancel := context.WithCancel(context.Background())
	headWrites := 0
	for name, c := range map[string]struct {
		ctx context.Context
		src []byte
		dev *mem
	}{
		"image swapped": {context.Background(), other, used(16 << 20)},
		"drive pulled out": {context.Background(), img, &mem{b: make([]byte, 16<<20), onWrite: func(_ *mem, off int64) error {
			if off == 2*Block {
				return errors.New("no such device")
			}
			return nil
		}}},
		"drive loses data": {context.Background(), img, &mem{b: make([]byte, 16<<20), onRead: func(b []byte, off int64) {
			if off == Block {
				b[5] ^= 1
			}
		}}},
		"drive loses the student": {context.Background(), img, &mem{b: make([]byte, 16<<20), onRead: func(b []byte, off int64) {
			if off == 16<<20-tail {
				b[5] ^= 1
			}
		}}},
		"drive loses the first block": {context.Background(), img, &mem{b: make([]byte, 16<<20), onRead: func(b []byte, off int64) {
			if off == 0 {
				b[5] ^= 1
			}
		}}},
		"stopped": {ctx, img, &mem{b: make([]byte, 16<<20), onWrite: func(_ *mem, off int64) error {
			if off == 0 {
				headWrites++
			}
			if off == Block {
				cancel()
			}
			return nil
		}}},
	} {
		if Write(c.ctx, bytes.NewReader(c.src), int64(len(img)), sum, extra, c.dev, nop) == nil {
			t.Error(name, "was reported as good")
		}
		if !startsEmpty(c.dev) {
			t.Error(name, "left boot data behind")
		}
	}
	if headWrites != 1 {
		t.Error("the start was written before the check:", headWrites)
	}
}

// A stick that claims more space than it has wraps around or drops data.
func TestFakeCapacity(t *testing.T) {
	img, sum := image(3 * Block)
	m := used(16 << 20)
	w := &wrap{m, 2 * Block}
	if Write(context.Background(), bytes.NewReader(img), int64(len(img)), sum, extra, w, nop) == nil {
		t.Fatal("accepted a drive with fake capacity")
	}
}

type wrap struct {
	*mem
	real int64
}

func (w *wrap) WriteAt(b []byte, off int64) (int, error) { return w.mem.WriteAt(b, off%w.real) }
func (w *wrap) ReadAt(b []byte, off int64) (int, error)  { return w.mem.ReadAt(b, off%w.real) }

func TestHash(t *testing.T) {
	img, sum := image(Block + 7)
	if err := Hash(context.Background(), bytes.NewReader(img), int64(len(img)), sum); err != nil {
		t.Fatal(err)
	}
	if Hash(context.Background(), bytes.NewReader(img[1:]), int64(len(img)-1), sum) == nil {
		t.Fatal("accepted a different image")
	}
}
