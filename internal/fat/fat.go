// Package fat computes the sectors of a small FAT16 volume that holds one file, QSPIFLASH.UF2,
// the UF2 view of a flash chip. Nothing is stored: the boot sector, the FATs and the root
// directory are worked out on demand, and the file and the free space after it are left to the
// caller (see Layout.DataStart).
package fat

import "github.com/go-uesm/qspiflashvolume/internal/uf2"

// The volume is a FAT16 with one file, QSPIFLASH.UF2, followed by free space for a dropped file.
// Nothing of it is stored: the sectors below are computed whenever the host reads them.
//
//	sector 0   boot sector
//	           FAT 1, FAT 2
//	           root directory (one sector)
//	dataStart  QSPIFLASH.UF2 (one UF2 block per sector), then free clusters
//
// SectorSize is the size of a sector of the volume in bytes.
const SectorSize = bps

const (
	bps         = 512 // bytes per sector
	maxClusters = 65000
	extraFree   = 1 << 20 // free space beyond the size of QSPIFLASH.UF2

	// QSPIFLASH is nine characters, one more than a short (8.3) FAT name holds. The file
	// therefore has a long name entry (VFAT) in front of its short entry. The long name
	// is exactly 13 characters, which is what one long name entry carries.
	fileName  = "QSPIFLASH.UF2"
	shortName = "QSPIFL~1UF2" // the 8.3 alias: 8 characters of name, 3 of extension
)

// Layout holds the geometry of the volume.
type Layout struct {
	flashSize int64
	NumBlocks uint32 // UF2 blocks in QSPIFLASH.UF2: one per 256 bytes of flash
	uf2Size   int64  // size of QSPIFLASH.UF2 in bytes
	spc       uint32 // sectors per cluster
	uf2Clust  uint32 // clusters of QSPIFLASH.UF2
	clusters  uint32 // all clusters
	fatSecs   uint32 // sectors per FAT
	DataStart uint32 // first sector of the data area: QSPIFLASH.UF2 starts here, one block per sector
	Total     uint32 // sectors of the whole volume
}

// New returns the volume for a flash of flashSize bytes.
func New(flashSize int64) Layout {
	l := Layout{flashSize: flashSize, NumBlocks: uint32(flashSize / uf2.Payload)}
	l.uf2Size = int64(l.NumBlocks) * uf2.BlockSize
	for spc := uint32(1); ; spc *= 2 { // grow the clusters until the count fits FAT16
		cb := int64(spc) * bps
		l.uf2Clust = uint32((l.uf2Size + cb - 1) / cb)
		free := uint32((l.uf2Size + extraFree + cb - 1) / cb)
		if l.clusters = l.uf2Clust + free; l.clusters <= maxClusters {
			l.spc = spc
			break
		}
	}
	l.fatSecs = (l.clusters + 2) * 2 / bps
	if (l.clusters+2)*2%bps != 0 {
		l.fatSecs++
	}
	l.DataStart = 1 + 2*l.fatSecs + 1
	l.Total = l.DataStart + l.clusters*l.spc
	return l
}

func put16(b []byte, i int, x uint16) { b[i], b[i+1] = byte(x), byte(x>>8) }
func put32(b []byte, i int, x uint32) {
	b[i], b[i+1], b[i+2], b[i+3] = byte(x), byte(x>>8), byte(x>>16), byte(x>>24)
}

// Sector fills b[:SectorSize] with sector s of the part before the data area (s < DataStart).
func (l *Layout) Sector(s uint32, b []byte) {
	clear(b[:bps])
	fat1 := uint32(1)
	root := fat1 + 2*l.fatSecs
	switch {
	case s == 0: // boot sector
		copy(b, []byte{0xEB, 0x3C, 0x90})
		copy(b[3:], "MSDOS5.0")
		put16(b, 11, bps)
		b[13] = byte(l.spc)
		put16(b, 14, 1) // reserved sectors
		b[16] = 2       // FAT copies
		put16(b, 17, bps/32)
		if l.Total < 65536 {
			put16(b, 19, uint16(l.Total))
		} else {
			put32(b, 32, l.Total)
		}
		b[21] = 0xF8
		put16(b, 22, uint16(l.fatSecs))
		put16(b, 24, 63)
		put16(b, 26, 255)
		b[36] = 0x80
		b[38] = 0x29
		put32(b, 39, 0x51535049) // volume serial
		copy(b[43:], "QSPIFLASH  ")
		copy(b[54:], "FAT16   ")
		b[510], b[511] = 0x55, 0xAA
	case s >= fat1 && s < root: // FAT 1 and FAT 2: QSPIFLASH.UF2 is one chain from cluster 2
		idx := (s - fat1) % l.fatSecs
		last := 1 + l.uf2Clust
		for i := uint32(0); i < bps/2; i++ {
			c := idx*(bps/2) + i
			var e uint16
			switch {
			case c == 0:
				e = 0xFFF8
			case c == 1, c == last:
				e = 0xFFFF
			case c > 1 && c < last:
				e = uint16(c + 1)
			}
			put16(b, int(i*2), e)
		}
	case s == root:
		copy(b, "QSPIFLASH  ")
		b[11] = 0x08 // volume label
		longNameEntry(b[32:64])
		file := b[64:96]
		copy(file, shortName)
		file[11] = 0x20 // archive
		put16(file, 24, 0x5821)
		put16(file, 26, 2) // first cluster
		put32(file, 28, uint32(l.uf2Size))
	}
}

// longNameEntry fills the directory entry that holds fileName and comes right before the
// short entry. The checksum of the short name ties the two together; if it is wrong, the
// host ignores the long name and shows the alias.
func longNameEntry(e []byte) {
	e[0] = 0x41  // the last, and only, long name entry: number 1
	e[11] = 0x0F // attribute: long name
	var sum byte
	for i := 0; i < len(shortName); i++ {
		sum = (sum>>1 | sum<<7) + shortName[i] // rotate right by one, then add
	}
	e[13] = sum
	for i, off := range [13]int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} { // UTF-16, low byte first
		e[off] = fileName[i]
	}
}
