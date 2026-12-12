package uf2

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackGivesBlocksThatParseBack(t *testing.T) {
	img := make([]byte, 4*Payload)
	for i := range img {
		img[i] = byte(i * 7)
	}
	file := Pack(img, 0xCAFE)
	require.Len(t, file, 4*BlockSize)

	for n := 0; n < 4; n++ {
		b, ok := Parse(file[n*BlockSize:])
		require.True(t, ok, "block %d", n)
		assert.Equal(t, Block{
			Addr: uint32(n * Payload), Data: img[n*Payload : (n+1)*Payload],
			BlockNo: uint32(n), NumBlocks: 4, Family: 0xCAFE,
		}, b, "block %d", n)
	}
}

func TestPutThenParseGivesTheBlockBack(t *testing.T) {
	want := Block{Addr: 0x1234 * Payload, Data: make([]byte, Payload), BlockNo: 7, NumBlocks: 9, Family: 5}
	want.Data[0], want.Data[Payload-1] = 0xA5, 0x5A
	buf := make([]byte, BlockSize+10)
	for i := range buf {
		buf[i] = 0xAA // Put must not depend on what the buffer held
	}
	want.Put(buf)

	got, ok := Parse(buf)
	require.True(t, ok)
	assert.Equal(t, want, got)
	assert.Equal(t, byte(0xAA), buf[BlockSize], "Put writes exactly one block")
	assert.Equal(t, make([]byte, 508-(32+Payload)), buf[32+Payload:508], "the unused part of the block is zero")
}

func TestParseRejectsWhatIsNotABlockOfOurShape(t *testing.T) {
	good := Pack(make([]byte, Payload), 1)
	field := func(off, v int) []byte { // set a 32-bit field
		b := append([]byte(nil), good...)
		binary.LittleEndian.PutUint32(b[off:], uint32(v))
		return b
	}
	for name, b := range map[string][]byte{
		"start magic 0":  field(0, 0),
		"start magic 1":  field(4, 0),
		"end magic":      field(508, 0),
		"no family flag": field(8, 0),
		"other flags":    field(8, 0x2001),
		"payload size":   field(16, 128),
		"too short":      good[:BlockSize-1],
		"empty":          nil,
	} {
		_, ok := Parse(b)
		assert.False(t, ok, name)
	}
	_, ok := Parse(good)
	assert.True(t, ok, "the unmodified block must parse")
}
