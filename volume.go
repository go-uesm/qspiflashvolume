// Package qspiflashvolume exposes a whole NOR flash chip as a UF2 drive, as a block device for
// USB Mass Storage. It does for an external flash chip what a UF2 bootloader does for the
// program flash.
//
// The host sees a small FAT16 volume holding one file, QSPIFLASH.UF2: the whole flash as UF2
// blocks, generated on every read. Copy it out to back up the chip. To restore, drop that
// file back on the drive. The FAT is never parsed on writes: every 512-byte sector the
// host writes is inspected, and only the blocks of QSPIFLASH.UF2 (same family, numBlocks and
// address) are programmed into the flash. Everything else (FAT updates, .DS_Store, other
// UF2 files) is dropped.
//
// The package only reads and writes. A policy such as a read-only mode belongs to the
// application: wrap WriteAt. Status reports the progress of a write session.
//
// WriteAt never fails because of what is written. TinyGo's msc turns any error from WriteAt
// into "medium not present", and the host then ejects the drive and resets the USB link.
// So a refused or failed write is dropped silently, and a failure shows in Status.Err.
//
// *Volume satisfies TinyGo's machine.BlockDevice. The package does not import machine, so it
// is tested on the host.
package qspiflashvolume

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/go-uesm/qspiflashvolume/internal/fat"
	"github.com/go-uesm/qspiflashvolume/internal/uf2"
)

// FamilyID is the UF2 family ID of QSPIFLASH.UF2 ("QSPI" in ASCII). It differs from the family
// IDs of microcontroller bootloaders, so a firmware UF2 dropped by mistake is ignored.
const FamilyID uint32 = 0x51535049

const (
	minSize = 512 << 10
	maxSize = 64 << 20
	sector  = 4096 // erase unit of NOR flash
	bps     = fat.SectorSize
)

var (
	// ErrSize is returned by New for a size that is not a multiple of 4096 from 512 KiB to 64 MiB.
	ErrSize = errors.New("qspiflashvolume: unsupported flash size")
	// ErrVerify is the Status.Err of a sector that read back different from what was written.
	ErrVerify = errors.New("qspiflashvolume: verify failed")

	errRange = errors.New("qspiflashvolume: unaligned or out of range access")
	errTrim  = errors.New("qspiflashvolume: erase refused")
)

// Flash is the set of flash operations Volume needs. Each one is complete when it returns.
// tinygo.org/x/drivers/flash.Device does not wait for an erase to end, so it needs a thin
// wrapper that does; see examples/wio-terminal.
type Flash interface {
	ReadAt(p []byte, off int64) (int, error)
	// WriteAt programs an erased area (NOR flash can only clear bits).
	WriteAt(p []byte, off int64) (int, error)
	// EraseSector erases the 4 KiB sector n (address n*4096).
	EraseSector(n uint32) error
}

// Status describes the current (or last) write session. After a failure the rest of the
// session is dropped, until Reset. Total is always the number of
// blocks of QSPIFLASH.UF2. The application can tell where it is from the fields: Err != nil means
// failed; Done == 0 means no session; Done < Total means writing; otherwise it is done.
type Status struct {
	Done  uint32 // distinct blocks received
	Total uint32
	Err   error // why the session failed, or nil
}

// Volume is the virtual FAT16 volume. It satisfies machine.BlockDevice.
type Volume struct {
	layout fat.Layout // a named field, so that its exported members stay out of Volume
	dev    Flash

	mu   sync.Mutex
	err  error  // the session failed; later blocks are refused with it
	seen []byte // bitmap of the blocks received; nil until the first one. Kept until Reset
	got  uint32 // number of bits set in seen

	acc    []byte // sector being assembled
	orig   []byte // its content when loaded; reused to verify
	accSec int64  // index of the sector in acc, or -1
}

// New returns a Volume that exposes the size-byte flash dev.
func New(dev Flash, size int64) (*Volume, error) {
	if size < minSize || size > maxSize || size%sector != 0 {
		return nil, ErrSize
	}
	return &Volume{layout: fat.New(size), dev: dev, accSec: -1}, nil
}

// Status returns the progress of the write session as one consistent snapshot.
func (v *Volume) Status() Status {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Status{Done: v.got, Total: v.layout.NumBlocks, Err: v.err}
}

// Reset forgets the current or last session, whatever its outcome, so the next block starts
// a new one. A session in progress is dropped: the sector being assembled (up to 4 KiB) is
// not written, while earlier sectors stay written. Dropping the same file again completes it.
func (v *Volume) Reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.err, v.seen, v.got = nil, nil, 0
	v.acc, v.orig, v.accSec = nil, nil, -1
}

// ReadAt reads from logical address off.
func (v *Volume) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errRange
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	var sec [bps]byte
	for n < len(p) {
		pos := off + int64(n)
		if pos >= v.Size() {
			return n, io.EOF
		}
		if err := v.readSector(uint32(pos/bps), sec[:]); err != nil {
			return n, err
		}
		n += copy(p[n:], sec[pos%bps:])
	}
	return n, nil
}

// readSector fills b[:bps] with logical sector s. Sector k of the data area is block k of
// QSPIFLASH.UF2; the sectors after the last block are free space and read as zeros.
func (v *Volume) readSector(s uint32, b []byte) error {
	if s < v.layout.DataStart {
		v.layout.Sector(s, b)
		return nil
	}
	clear(b[:bps])
	k := s - v.layout.DataStart
	if k >= v.layout.NumBlocks {
		return nil
	}
	var data [uf2.Payload]byte
	if _, err := v.dev.ReadAt(data[:], int64(k)*uf2.Payload); err != nil {
		return err
	}
	uf2.Block{Addr: k * uf2.Payload, Data: data[:], BlockNo: k, NumBlocks: v.layout.NumBlocks, Family: FamilyID}.Put(b)
	return nil
}

// WriteAt writes at logical address off. Both off and len(p) must be multiples of 512.
func (v *Volume) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off%bps != 0 || len(p)%bps != 0 || off+int64(len(p)) > v.Size() {
		return 0, errRange
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := 0; i < len(p); i += bps {
		if uint32((off+int64(i))/bps) < v.layout.DataStart {
			continue // boot sector, FATs and root directory: dropped
		}
		v.accept(p[i : i+bps])
	}
	return len(p), nil
}

// accept handles one sector written to the data area. It has no error to return: a failure
// is kept in v.err for Status (see the package comment).
func (v *Volume) accept(sec []byte) {
	b, ok := uf2.Parse(sec)
	if !ok || b.Family != FamilyID || b.NumBlocks != v.layout.NumBlocks || b.BlockNo >= v.layout.NumBlocks ||
		b.Addr != b.BlockNo*uf2.Payload {
		return // not a block of QSPIFLASH.UF2: drop silently
	}
	if v.err != nil {
		return // failed: drop everything until Reset
	}
	if v.seen == nil { // the first block opens a session
		v.seen = make([]byte, (v.layout.NumBlocks+7)/8)
		v.acc, v.orig = make([]byte, sector), make([]byte, sector)
	}
	bit := byte(1) << (b.BlockNo % 8)
	if v.seen[b.BlockNo/8]&bit != 0 {
		return // a repeated block, or one arriving after the session is complete
	}
	v.seen[b.BlockNo/8] |= bit
	v.got++

	err := v.apply(b)
	if err == nil && v.got == v.layout.NumBlocks {
		err = v.flush()
		v.acc, v.orig = nil, nil
	}
	if err != nil {
		v.err, v.acc, v.orig = err, nil, nil
	}
}

// apply copies a block into the sector buffer, writing out the previous sector first
// when the block belongs to another one.
func (v *Volume) apply(b uf2.Block) error {
	sec := int64(b.Addr) / sector
	if sec != v.accSec {
		if err := v.flush(); err != nil {
			return err
		}
		if _, err := v.dev.ReadAt(v.orig, sec*sector); err != nil {
			return err
		}
		copy(v.acc, v.orig)
		v.accSec = sec
	}
	copy(v.acc[b.Addr%sector:], b.Data)
	return nil
}

// flush writes the sector buffer if it differs from the flash: erase, program, verify.
func (v *Volume) flush() error {
	if v.accSec < 0 {
		return nil
	}
	sec := v.accSec
	v.accSec = -1
	if bytes.Equal(v.acc, v.orig) {
		return nil
	}
	if err := v.dev.EraseSector(uint32(sec)); err != nil {
		return err
	}
	if _, err := v.dev.WriteAt(v.acc, sec*sector); err != nil {
		return err
	}
	if _, err := v.dev.ReadAt(v.orig, sec*sector); err != nil {
		return err
	}
	if !bytes.Equal(v.acc, v.orig) {
		return ErrVerify
	}
	return nil
}

// Size is the size of the volume in bytes.
func (v *Volume) Size() int64 { return int64(v.layout.Total) * bps }

// WriteBlockSize and EraseBlockSize are the 512-byte sector, so every write reaches
// WriteAt as the host sent it.
func (v *Volume) WriteBlockSize() int64 { return bps }
func (v *Volume) EraseBlockSize() int64 { return bps }

// EraseBlocks is always refused so that UNMAP (TRIM) cannot erase data by accident.
func (v *Volume) EraseBlocks(start, len int64) error { return errTrim }
