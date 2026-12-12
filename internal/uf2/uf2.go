// Package uf2 encodes and decodes the UF2 (USB Flashing Format) blocks that qspiflashvolume
// uses: 256 bytes of payload each, tagged with a family ID. See https://github.com/microsoft/uf2.
package uf2

import "encoding/binary"

const (
	BlockSize = 512 // size of one block on the wire
	Payload   = 256 // bytes of flash carried by one block

	magicStart0  = 0x0A324655 // "UF2\n"
	magicStart1  = 0x9E5D5157
	magicEnd     = 0x0AB16F30
	flagFamilyID = 0x00002000
)

// Block is one UF2 block. Data aliases the buffer given to Parse.
type Block struct {
	Addr      uint32 // flash address of Data
	Data      []byte // Payload bytes
	BlockNo   uint32
	NumBlocks uint32
	Family    uint32
}

// Parse decodes the 512-byte block in sec. It accepts only well-formed blocks of the
// shape this package writes: family ID flag set and exactly Payload bytes of data.
func Parse(sec []byte) (Block, bool) {
	le := binary.LittleEndian
	if len(sec) < BlockSize || le.Uint32(sec[0:]) != magicStart0 || le.Uint32(sec[4:]) != magicStart1 ||
		le.Uint32(sec[508:]) != magicEnd || le.Uint32(sec[8:]) != flagFamilyID || le.Uint32(sec[16:]) != Payload {
		return Block{}, false
	}
	return Block{
		Addr:      le.Uint32(sec[12:]),
		Data:      sec[32 : 32+Payload],
		BlockNo:   le.Uint32(sec[20:]),
		NumBlocks: le.Uint32(sec[24:]),
		Family:    le.Uint32(sec[28:]),
	}, true
}

// Put encodes b into dst, which must be at least BlockSize long.
func (b Block) Put(dst []byte) {
	le := binary.LittleEndian
	clear(dst[:BlockSize])
	le.PutUint32(dst[0:], magicStart0)
	le.PutUint32(dst[4:], magicStart1)
	le.PutUint32(dst[8:], flagFamilyID)
	le.PutUint32(dst[12:], b.Addr)
	le.PutUint32(dst[16:], Payload)
	le.PutUint32(dst[20:], b.BlockNo)
	le.PutUint32(dst[24:], b.NumBlocks)
	le.PutUint32(dst[28:], b.Family)
	copy(dst[32:], b.Data)
	le.PutUint32(dst[508:], magicEnd)
}

// Pack converts a flash image into a UF2 file. len(image) must be a multiple of Payload.
// The package itself only needs Pack to build files in tests.
func Pack(image []byte, family uint32) []byte {
	n := len(image) / Payload
	out := make([]byte, n*BlockSize)
	for i := 0; i < n; i++ {
		Block{
			Addr: uint32(i * Payload), Data: image[i*Payload : (i+1)*Payload],
			BlockNo: uint32(i), NumBlocks: uint32(n), Family: family,
		}.Put(out[i*BlockSize:])
	}
	return out
}
