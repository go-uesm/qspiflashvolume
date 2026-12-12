package fat

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var le = binary.LittleEndian

// volume builds the part of the volume that layout.meta computes, followed by empty data
// area, so the whole thing can be checked as a disk image.
func volume(l Layout) []byte {
	img := make([]byte, int(l.Total)*bps)
	for s := uint32(0); s < l.DataStart; s++ {
		l.Sector(s, img[int(s)*bps:])
	}
	return img
}

func TestNewLayoutOf4MiB(t *testing.T) {
	want := Layout{
		flashSize: 4 << 20,
		NumBlocks: 16384,   // 4 MiB / 256 bytes
		uf2Size:   8 << 20, // 512 bytes per block
		spc:       1,
		uf2Clust:  16384,
		clusters:  16384 + 18432, // QSPIFLASH.UF2, then its size plus 1 MiB of free space
		fatSecs:   137,           // (34816 + 2) entries of 2 bytes, in 512-byte sectors
		DataStart: 1 + 2*137 + 1, // boot sector, two FATs, root directory
		Total:     276 + 34816,
	}
	assert.Equal(t, want, New(4<<20))
}

func TestVolumeIsFAT16ForEverySupportedSize(t *testing.T) {
	for _, size := range []int64{512 << 10, 1 << 20, 2 << 20, 3 << 20, 4 << 20, 8 << 20, 12 << 20,
		16 << 20, 31 << 20, 32 << 20, 33 << 20, 64 << 20} {
		l := New(size)
		cb := int64(l.spc) * bps
		free := int64(l.clusters-l.uf2Clust) * cb
		msg := "flash size %d"

		assert.Equal(t, uint32(size/256), l.NumBlocks, msg, size)
		assert.Equal(t, 2*size, l.uf2Size, msg, size)
		assert.GreaterOrEqual(t, int(l.clusters), 4085, msg, size) // below that it would be FAT12
		assert.LessOrEqual(t, int(l.clusters), 65524, msg, size)
		assert.Zero(t, l.spc&(l.spc-1), "sectors per cluster is a power of two: "+msg, size)
		assert.GreaterOrEqual(t, int64(l.uf2Clust)*cb, l.uf2Size, "QSPIFLASH.UF2 fits its clusters: "+msg, size)
		assert.Less(t, int64(l.uf2Clust-1)*cb, l.uf2Size, "no spare cluster for QSPIFLASH.UF2: "+msg, size)
		assert.GreaterOrEqual(t, free, l.uf2Size, "a UF2 file can always be dropped: "+msg, size)
		assert.GreaterOrEqual(t, int(l.fatSecs)*bps, int(l.clusters+2)*2, "FAT holds every cluster: "+msg, size)
		assert.Less(t, int(l.fatSecs-1)*bps, int(l.clusters+2)*2, "FAT has no spare sector: "+msg, size)
		assert.Equal(t, l.DataStart+l.clusters*l.spc, l.Total, msg, size)
	}
}

func TestBootSector(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int64
		total   uint32 // total sectors expected in the 16-bit field (0 if it needs the 32-bit one)
		spc     byte
		is32    bool
		sectors uint32
	}{
		{"small volume: 16-bit sector count", 4 << 20, 35092, 1, false, 35092},
		{"big volume: 32-bit sector count", 16 << 20, 0, 4, true, New(16 << 20).Total},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := New(tc.size)
			require.Equal(t, tc.is32, l.Total > 65535, "the case must exercise the sector count it is named for")
			b := make([]byte, bps)
			for i := range b {
				b[i] = 0xAA // meta must not depend on what the buffer held
			}
			l.Sector(0, b)

			assert.Equal(t, []byte{0xEB, 0x3C, 0x90}, b[:3])
			assert.Equal(t, uint16(bps), le.Uint16(b[11:]), "bytes per sector")
			assert.Equal(t, tc.spc, b[13], "sectors per cluster")
			assert.Equal(t, uint16(1), le.Uint16(b[14:]), "reserved sectors")
			assert.Equal(t, byte(2), b[16], "FATs")
			assert.Equal(t, uint16(bps/32), le.Uint16(b[17:]), "root directory entries: one sector")
			assert.Equal(t, uint16(tc.total), le.Uint16(b[19:]), "16-bit total sectors")
			assert.Equal(t, byte(0xF8), b[21], "media descriptor")
			assert.Equal(t, uint16(l.fatSecs), le.Uint16(b[22:]), "sectors per FAT")
			if tc.is32 {
				assert.Equal(t, tc.sectors, le.Uint32(b[32:]), "32-bit total sectors")
			} else {
				assert.Zero(t, le.Uint32(b[32:]), "32-bit total sectors unused")
			}
			assert.Equal(t, "QSPIFLASH  ", string(b[43:54]), "volume label")
			assert.Equal(t, "FAT16   ", string(b[54:62]))
			assert.Equal(t, []byte{0x55, 0xAA}, b[510:512], "boot signature")
		})
	}
}

func TestFATHasOneChainForTheFile(t *testing.T) {
	for _, size := range []int64{512 << 10, 4 << 20, 16 << 20} {
		l := New(size)
		fat := make([]byte, int(l.fatSecs)*bps)
		fat2 := make([]byte, len(fat))
		for s := uint32(0); s < l.fatSecs; s++ {
			l.Sector(1+s, fat[int(s)*bps:])
			l.Sector(1+l.fatSecs+s, fat2[int(s)*bps:])
		}
		assert.Equal(t, fat, fat2, "FAT 2 is a copy of FAT 1")

		entry := func(c uint32) uint16 { return le.Uint16(fat[c*2:]) }
		last := 1 + l.uf2Clust
		assert.Equal(t, uint16(0xFFF8), entry(0), "media entry")
		assert.Equal(t, uint16(0xFFFF), entry(1), "reserved entry")
		for c := uint32(2); c < last; c++ {
			require.Equal(t, uint16(c+1), entry(c), "cluster %d points to the next one", c)
		}
		assert.Equal(t, uint16(0xFFFF), entry(last), "the last cluster of QSPIFLASH.UF2 ends the chain")
		for c := last + 1; c < uint32(len(fat)/2); c++ { // free clusters, and the unused rest of the last FAT sector
			require.Zero(t, entry(c), "cluster %d is free", c)
		}
	}
}

func TestRootDirectoryHoldsTheLabelAndTheFile(t *testing.T) {
	l := New(4 << 20)
	b := make([]byte, bps)
	for i := range b {
		b[i] = 0xAA
	}
	l.Sector(1+2*l.fatSecs, b)

	assert.Equal(t, "QSPIFLASH  ", string(b[:11]))
	assert.Equal(t, byte(0x08), b[11], "the first entry is the volume label")

	// The long name entry, which holds "QSPIFLASH.UF2" as 13 UTF-16 characters.
	long := b[32:64]
	assert.Equal(t, byte(0x41), long[0], "the last, and only, long name entry")
	assert.Equal(t, byte(0x0F), long[11], "attribute: long name")
	assert.Zero(t, long[12], "type")
	assert.Zero(t, le.Uint16(long[26:]), "first cluster of a long name entry")
	var name []rune
	for _, off := range []int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} {
		name = append(name, rune(le.Uint16(long[off:])))
	}
	assert.Equal(t, "QSPIFLASH.UF2", string(name))

	// The short entry it belongs to: the 8.3 alias, the cluster and the size.
	short := b[64:96]
	assert.Equal(t, "QSPIFL~1UF2", string(short[:11]))
	assert.Equal(t, byte(0x20), short[11], "attribute: archive")
	assert.Equal(t, uint16(2), le.Uint16(short[26:]), "first cluster")
	assert.Equal(t, uint32(8<<20), le.Uint32(short[28:]), "size of the file")

	// The checksum that ties them together: by the formula of the specification, and as a
	// number worked out separately.
	var sum byte
	for _, c := range []byte("QSPIFL~1UF2") {
		sum = ((sum & 1) << 7) + (sum >> 1) + c
	}
	assert.Equal(t, sum, long[13])
	assert.Equal(t, byte(0xEF), long[13], "checksum of QSPIFL~1UF2")

	assert.Equal(t, make([]byte, bps-96), b[96:], "no more entries, and the leftover of the buffer is cleared")
}

// The real thing: fsck_msdos, where it exists (macOS). The data area is left empty; its
// content does not matter for the file system.
func TestFsckAcceptsTheVolume(t *testing.T) {
	fsck, err := exec.LookPath("fsck_msdos")
	if err != nil {
		t.Skip("fsck_msdos is not available")
	}
	for _, size := range []int64{512 << 10, 4 << 20, 16 << 20} {
		file := filepath.Join(t.TempDir(), "vol.img")
		require.NoError(t, os.WriteFile(file, volume(New(size)), 0o644))
		out, err := exec.Command(fsck, "-n", file).CombinedOutput()
		assert.NoError(t, err, "flash size %d:\n%s", size, out)
	}
}
