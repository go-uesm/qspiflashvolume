package qspiflashvolume

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/go-uesm/qspiflashvolume/internal/uf2"
)

const flashSize = 4 << 20

// fakeFlash is a NOR flash: programming can only clear bits, so a write needs an erase first.
type fakeFlash struct {
	mem      []byte
	erases   int
	programs int
	corrupt  bool // flip one bit after each program
}

func newFake() *fakeFlash {
	f := &fakeFlash{mem: make([]byte, flashSize)}
	rand.New(rand.NewSource(1)).Read(f.mem) // never blank, so a missing erase shows
	return f
}

func (f *fakeFlash) ReadAt(p []byte, off int64) (int, error) { return copy(p, f.mem[off:]), nil }

func (f *fakeFlash) WriteAt(p []byte, off int64) (int, error) {
	for i, b := range p {
		f.mem[off+int64(i)] &= b
	}
	f.programs++
	if f.corrupt {
		f.mem[off] ^= 1
	}
	return len(p), nil
}

func (f *fakeFlash) EraseSector(n uint32) error {
	copy(f.mem[int(n)*sector:], bytes.Repeat([]byte{0xff}, sector))
	f.erases++
	return nil
}

func newVolume(t *testing.T, f *fakeFlash) *Volume {
	t.Helper()
	v, err := New(f, int64(len(f.mem)))
	require.NoError(t, err)
	return v
}

func uf2Off(v *Volume) int64 { return int64(v.layout.DataStart) * bps }

// freeOff is the start of the free space, where the host puts a dropped file. The free space
// ends the volume and is as large as QSPIFLASH.UF2 plus 1 MiB (see the README).
func freeOff(v *Volume) int64 { return v.Size() - int64(v.layout.NumBlocks)*bps - 1<<20 }

// hostWrite plays the host: one 512-byte sector per write, as the MSC layer delivers it.
func hostWrite(t *testing.T, v *Volume, off int64, data []byte) {
	t.Helper()
	for i := 0; i < len(data); i += bps {
		n, err := v.WriteAt(data[i:i+bps], off+int64(i))
		require.NoError(t, err, "WriteAt must not fail because of what is written")
		require.Equal(t, bps, n)
	}
}

// sameBytes compares big buffers. assert.Equal would print all of them when they differ.
func sameBytes(t *testing.T, want, got []byte, what string) {
	t.Helper()
	if !assert.Equal(t, len(want), len(got), "%s: length", what) {
		return
	}
	for i := range want {
		if want[i] != got[i] {
			assert.Fail(t, fmt.Sprintf("%s: first difference at offset %d (want %#02x, got %#02x)", what, i, want[i], got[i]))
			return
		}
	}
}

// modified returns img with the given 4 KiB sectors changed all over.
func modified(img []byte, sectors ...int) []byte {
	out := append([]byte(nil), img...)
	for _, s := range sectors {
		for i := 0; i < 100; i++ {
			out[s*sector+i*41] ^= 0x5A
		}
	}
	return out
}

func every(n, step int) []int {
	var s []int
	for i := 0; i < n; i += step {
		s = append(s, i)
	}
	return s
}

func done(v *Volume) bool { st := v.Status(); return st.Err == nil && st.Done == st.Total }

func TestNewChecksTheSize(t *testing.T) {
	for _, size := range []int64{0, 256 << 10, flashSize + 1, 128 << 20} {
		_, err := New(newFake(), size)
		assert.ErrorIs(t, err, ErrSize, "size %d", size)
	}
	for _, size := range []int64{512 << 10, flashSize, 64 << 20} {
		_, err := New(nil, size)
		assert.NoError(t, err, "size %d", size)
	}
}

func TestReadingGivesTheUF2FileOfTheFlash(t *testing.T) {
	f := newFake()
	v := newVolume(t, f)

	want := uf2.Pack(f.mem, FamilyID)
	got := make([]byte, len(want))
	n, err := v.ReadAt(got, uf2Off(v))
	require.NoError(t, err)
	assert.Equal(t, len(want), n)
	sameBytes(t, want, got, "QSPIFLASH.UF2")

	after := make([]byte, bps) // the sector right behind the last block is free space
	_, err = v.ReadAt(after, uf2Off(v)+int64(len(want)))
	require.NoError(t, err)
	assert.Equal(t, make([]byte, bps), after, "free space reads as zeros")

	full := make([]byte, v.Size())
	_, err = v.ReadAt(full, 0)
	require.NoError(t, err)
	for _, r := range [][2]int{{0, 1}, {510, 4}, {int(uf2Off(v)) - 300, 600}, {int(uf2Off(v)) + 700, 1500}, {len(full) - 100, 100}} {
		p := make([]byte, r[1])
		n, err := v.ReadAt(p, int64(r[0]))
		require.NoError(t, err, "read at %d", r[0])
		assert.Equal(t, r[1], n)
		sameBytes(t, full[r[0]:r[0]+r[1]], p, fmt.Sprintf("read at %d", r[0]))
	}

	n, err = v.ReadAt(make([]byte, 200), int64(len(full)-50))
	assert.Equal(t, 50, n, "a read past the end returns what is left")
	assert.ErrorIs(t, err, io.EOF)
	_, err = v.ReadAt(make([]byte, 1), -1)
	assert.Error(t, err)
}

func TestWritingAFile(t *testing.T) {
	for name, where := range map[string]func(*Volume) int64{"dropped in the free space": freeOff, "over QSPIFLASH.UF2": uf2Off} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			v := newVolume(t, f)
			changed := []int{3, 4, 100, 1023}
			newImg := modified(f.mem, changed...)

			hostWrite(t, v, where(v), uf2.Pack(newImg, FamilyID))
			assert.Equal(t, Status{Done: flashSize / uf2.Payload, Total: flashSize / uf2.Payload}, v.Status())
			sameBytes(t, newImg, f.mem, "flash")
			assert.Equal(t, len(changed), f.erases, "one erase per changed sector")

			// Restoring the same content again must not wear the flash.
			v.Reset()
			erases, programs := f.erases, f.programs
			hostWrite(t, v, where(v), uf2.Pack(newImg, FamilyID))
			assert.True(t, done(v))
			assert.Equal(t, erases, f.erases)
			assert.Equal(t, programs, f.programs)
		})
	}
}

func TestBlocksMayArriveInAnyOrderAndRepeat(t *testing.T) {
	f := newFake()
	v := newVolume(t, f)
	newImg := modified(f.mem, every(flashSize/sector, 3)...)
	file := uf2.Pack(newImg, FamilyID)
	var blocks [][]byte
	for i := 0; i < len(file); i += bps {
		blocks = append(blocks, file[i:i+bps])
	}
	rand.New(rand.NewSource(5)).Shuffle(len(blocks), func(i, j int) { blocks[i], blocks[j] = blocks[j], blocks[i] })
	var stream []byte
	for i, b := range blocks {
		stream = append(stream, b...)
		if i%10 == 0 {
			stream = append(stream, b...)
		}
	}

	hostWrite(t, v, freeOff(v), stream)
	assert.True(t, done(v), "status %+v", v.Status())
	sameBytes(t, newImg, f.mem, "flash")
}

func TestWhatIsNotQSPIUF2IsDropped(t *testing.T) {
	file := uf2.Pack(modified(newFake().mem, 1, 2), FamilyID)
	badAddr := append([]byte(nil), file[:bps]...)
	binary.LittleEndian.PutUint32(badAddr[12:], 256*7) // block 0 claims block 7's address
	junk := make([]byte, 16*bps)
	rand.New(rand.NewSource(3)).Read(junk)

	cases := map[string]func(v *Volume) ([]byte, int64){
		"random data":        func(v *Volume) ([]byte, int64) { return junk, freeOff(v) },
		"another family":     func(v *Volume) ([]byte, int64) { return uf2.Pack(newFake().mem, 0x55114460), freeOff(v) },
		"another image size": func(v *Volume) ([]byte, int64) { return uf2.Pack(newFake().mem[:4096], FamilyID), freeOff(v) },
		"address mismatch":   func(v *Volume) ([]byte, int64) { return badAddr, freeOff(v) },
		"block past the end": func(v *Volume) ([]byte, int64) {
			b := make([]byte, bps)
			uf2.Block{Addr: v.layout.NumBlocks * uf2.Payload, Data: make([]byte, uf2.Payload), BlockNo: v.layout.NumBlocks, NumBlocks: v.layout.NumBlocks, Family: FamilyID}.Put(b)
			return b, freeOff(v)
		},
		"FAT and root directory": func(v *Volume) ([]byte, int64) { return file[:8*bps], 0 }, // a valid block there is metadata
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			orig := append([]byte(nil), f.mem...)
			v := newVolume(t, f)
			data, off := c(v)
			hostWrite(t, v, off, data)
			assert.Equal(t, Status{Total: v.layout.NumBlocks}, v.Status())
			assert.Zero(t, f.erases+f.programs)
			sameBytes(t, orig, f.mem, "flash")
		})
	}
}

// A failure is reported through Status, never as an error from WriteAt: TinyGo's msc would
// turn such an error into "medium not present" and the host would eject the drive.
func TestAFailureIsReportedInStatusAndStaysUntilReset(t *testing.T) {
	f := newFake()
	f.corrupt = true
	v := newVolume(t, f)
	file := uf2.Pack(modified(f.mem, 0, 1), FamilyID)

	hostWrite(t, v, freeOff(v), file) // must not fail
	assert.ErrorIs(t, v.Status().Err, ErrVerify)

	f.corrupt = false // the chip is fine again, yet the rest is dropped rather than quietly written
	before := append([]byte(nil), f.mem...)
	hostWrite(t, v, freeOff(v), file)
	sameBytes(t, before, f.mem, "flash after the failure")
	assert.ErrorIs(t, v.Status().Err, ErrVerify)

	v.Reset()
	assert.Equal(t, Status{Total: v.layout.NumBlocks}, v.Status())
	hostWrite(t, v, freeOff(v), file)
	assert.True(t, done(v), "status %+v", v.Status())
}

func TestResetDropsASessionInProgress(t *testing.T) {
	f := newFake()
	orig := append([]byte(nil), f.mem...)
	v := newVolume(t, f)
	newImg := modified(f.mem, 0, 1, 2, 3, 4)
	file := uf2.Pack(newImg, FamilyID)
	got := 4*(sector/uf2.Payload) + 8 // stop half way into sector 4

	hostWrite(t, v, freeOff(v), file[:got*bps])
	assert.Equal(t, uint32(got), v.Status().Done)
	assert.False(t, done(v))

	v.Reset()
	sameBytes(t, newImg[:4*sector], f.mem[:4*sector], "sectors 0-3 are finished and stay written")
	sameBytes(t, orig[4*sector:5*sector], f.mem[4*sector:5*sector], "sector 4 was being assembled and is dropped")

	hostWrite(t, v, freeOff(v), file) // dropping the same file again completes the job
	assert.True(t, done(v))
	sameBytes(t, newImg, f.mem, "flash")
}

func TestAfterTheEndOnlyResetStartsANewSession(t *testing.T) {
	f := newFake()
	v := newVolume(t, f)
	first := modified(f.mem, 5)
	second := modified(first, 9)
	hostWrite(t, v, freeOff(v), uf2.Pack(first, FamilyID))
	require.True(t, done(v))

	// A few blocks arriving late must not open a new session: the display would fall back to "writing".
	st := v.Status()
	hostWrite(t, v, freeOff(v), uf2.Pack(first, FamilyID)[:5*bps])
	assert.Equal(t, st, v.Status())

	hostWrite(t, v, freeOff(v), uf2.Pack(second, FamilyID))
	sameBytes(t, first, f.mem, "another file without Reset is ignored")

	v.Reset()
	hostWrite(t, v, freeOff(v), uf2.Pack(second, FamilyID))
	sameBytes(t, second, f.mem, "flash after Reset")
}

func TestBadAccessIsRefused(t *testing.T) {
	f := newFake()
	orig := append([]byte(nil), f.mem...)
	v := newVolume(t, f)
	sec := make([]byte, bps)
	for name, c := range map[string]struct {
		p   []byte
		off int64
	}{"unaligned offset": {sec, freeOff(v) + 1}, "unaligned length": {sec[:100], freeOff(v)}, "negative": {sec, -bps}, "past the end": {sec, v.Size()}} {
		n, err := v.WriteAt(c.p, c.off)
		assert.ErrorIs(t, err, errRange, name)
		assert.Zero(t, n, name)
	}
	assert.Error(t, v.EraseBlocks(0, 1), "EraseBlocks must be refused so that TRIM cannot wipe the flash")
	assert.EqualValues(t, bps, v.WriteBlockSize())
	assert.EqualValues(t, bps, v.EraseBlockSize())
	sameBytes(t, orig, f.mem, "flash")
}
