// Package burn writes one verified image to one drive.
//
// The start of the image holds the partition table and boot code. It is written
// last, after everything else has been read back, so a drive that was pulled
// out, cancelled or failed its check does not start a PC.
package burn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"unsafe"
)

const (
	Block = 4 << 20
	align = 4096
	// The last MiB starts with the extra block (the student's details). The rest
	// is cleared because an older GPT keeps a second copy there.
	tail = 1 << 20
)

type Device interface {
	io.ReaderAt
	io.WriterAt
	// Sync returns once the drive reports that the data is stored.
	Sync() error
	Size() int64
	Close() error
}

// Buffer returns memory aligned for unbuffered disk access.
func Buffer(n int) []byte {
	b := make([]byte, n+align)
	off := int(-uintptr(unsafe.Pointer(&b[0])) & (align - 1))
	return b[off : off+n : off+n]
}

func roundUp(n int64) int64 { return (n + align - 1) / align * align }

// Hash reads the whole image and compares it with the signed SHA-256.
func Hash(ctx context.Context, src io.ReaderAt, size int64, want string) error {
	h := sha256.New()
	r := io.NewSectionReader(src, 0, size)
	buf := make([]byte, Block)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("the image does not match its signed checksum")
	}
	return nil
}

type Progress func(stage string, done, total int64)

// ExtraOffset is where the extra block starts on a drive of this size.
func ExtraOffset(size int64) int64 { return size/align*align - tail }

// Write puts the image at the start of the drive and extra in its last MiB.
func Write(ctx context.Context, src io.ReaderAt, size int64, want string, extra []byte, dev Device, progress Progress) error {
	total := roundUp(size) + tail
	if size < Block {
		return errors.New("the image is too small")
	}
	if len(extra) > tail {
		return errors.New("the extra block is too large")
	}
	if ExtraOffset(dev.Size()) < roundUp(size) {
		return fmt.Errorf("the drive is too small: it holds %d MB and %d MB are needed", dev.Size()/1e6, (total+1e6-1)/1e6)
	}
	last := Buffer(tail)
	copy(last, extra)
	zero := Buffer(Block)
	if _, err := dev.WriteAt(zero, 0); err != nil {
		return fmt.Errorf("could not erase the start of the drive: %w", err)
	}
	if err := dev.Sync(); err != nil {
		return err
	}

	head := Buffer(Block)
	buf := Buffer(Block)
	h := sha256.New()
	for off := int64(0); off < size; off += Block {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(Block, size-off)
		b := buf
		if off == 0 {
			b = head
		}
		if _, err := io.ReadFull(io.NewSectionReader(src, off, n), b[:n]); err != nil {
			return fmt.Errorf("could not read the image: %w", err)
		}
		h.Write(b[:n])
		if off > 0 {
			p := roundUp(n)
			clear(b[n:p])
			if _, err := dev.WriteAt(b[:p], off); err != nil {
				return fmt.Errorf("writing failed at %d MB: %w", off/1e6, err)
			}
		}
		progress("writing", off+n, size)
	}
	// This is the check that counts: it covers the very bytes that were written,
	// even if the file was swapped after an earlier check.
	if hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("the image changed while it was being written")
	}
	if _, err := dev.WriteAt(last, ExtraOffset(dev.Size())); err != nil {
		return fmt.Errorf("could not write the end of the drive: %w", err)
	}
	if err := dev.Sync(); err != nil {
		return fmt.Errorf("the drive did not confirm the data: %w", err)
	}

	v := sha256.New()
	v.Write(head[:min(Block, size)])
	for off := int64(Block); off < size; off += Block {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(Block, size-off)
		if err := readFull(dev, buf[:roundUp(n)], off); err != nil {
			return fmt.Errorf("reading back failed at %d MB: %w", off/1e6, err)
		}
		v.Write(buf[:n])
		progress("checking", off+n, size)
	}
	if hex.EncodeToString(v.Sum(nil)) != want {
		return errors.New("the drive did not keep the data correctly; throw it away")
	}
	if err := readFull(dev, buf[:tail], ExtraOffset(dev.Size())); err != nil {
		return fmt.Errorf("reading back the end of the drive failed: %w", err)
	}
	if !bytes.Equal(buf[:tail], last) {
		return errors.New("the drive did not keep the data correctly; throw it away")
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	fail := func(err error) error {
		dev.WriteAt(zero, 0)
		dev.Sync()
		return err
	}
	if _, err := dev.WriteAt(head, 0); err != nil {
		return fail(fmt.Errorf("writing the start of the drive failed: %w", err))
	}
	if err := dev.Sync(); err != nil {
		return fail(err)
	}
	if err := readFull(dev, buf, 0); err != nil {
		return fail(err)
	}
	if !bytes.Equal(buf, head) {
		return fail(errors.New("the drive did not keep the data correctly; throw it away"))
	}
	return nil
}

func readFull(r io.ReaderAt, b []byte, off int64) error {
	n, err := r.ReadAt(b, off)
	if n == len(b) {
		return nil
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// ReadExtra returns the first n bytes of the last MiB.
func ReadExtra(dev Device, n int) ([]byte, error) {
	b := Buffer(int(roundUp(int64(n))))
	if err := readFull(dev, b, ExtraOffset(dev.Size())); err != nil {
		return nil, fmt.Errorf("reading the end of the drive failed: %w", err)
	}
	return b[:n], nil
}

// Check reads a drive and reports whether it holds exactly the signed image.
func Check(ctx context.Context, size int64, want string, dev Device, progress Progress) error {
	if ExtraOffset(dev.Size()) < roundUp(size) {
		return errors.New("the drive is too small to hold the image")
	}
	h, buf := sha256.New(), Buffer(Block)
	for off := int64(0); off < size; off += Block {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(Block, size-off)
		if err := readFull(dev, buf[:roundUp(n)], off); err != nil {
			return fmt.Errorf("reading failed at %d MB: %w", off/1e6, err)
		}
		h.Write(buf[:n])
		progress("checking", off+n, size)
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("this drive differs from the current image")
	}
	return nil
}
