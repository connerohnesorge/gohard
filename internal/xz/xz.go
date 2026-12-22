// Package xz decompresses .xz files (the .xz file format 1.x, LZMA2
// filter only) in pure Go. GoHard needs it to read the chip databases
// of Project Apicula (internal/parts, #83); the standard library has
// no xz reader and GoHard takes no new dependencies.
//
// Decode never panics: any malformed input gives ErrCorrupt, and the
// output is capped by the caller.
package xz

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"hash/crc64"
)

// Errors.
var (
	ErrCorrupt  = errors.New("xz: corrupt input")
	ErrTooLarge = errors.New("xz: the decompressed data is too large")
	// ErrUnsupported is a filter chain other than LZMA2 alone.
	ErrUnsupported = errors.New("xz: unsupported filter")
)

var (
	magic    = []byte{0xfd, '7', 'z', 'X', 'Z', 0}
	crc64Tab = crc64.MakeTable(crc64.ECMA)
)

// Decode returns the decompressed content of src, which may hold
// several streams, or ErrTooLarge past limit bytes.
func Decode(src []byte, limit int) ([]byte, error) {
	d := &decoder{limit: limit}
	if len(src) == 0 {
		return nil, ErrCorrupt
	}
	for len(src) > 0 {
		n, err := d.stream(src)
		if err != nil {
			return nil, err
		}
		src = src[n:]
		for len(src) >= 4 && binary.LittleEndian.Uint32(src) == 0 {
			src = src[4:] // stream padding
		}
	}
	return d.out, nil
}

type decoder struct {
	out   []byte
	limit int
}

// stream decodes one stream and returns its length.
func (d *decoder) stream(src []byte) (int, error) {
	if len(src) < 12 || !bytes.Equal(src[:6], magic) || src[6] != 0 ||
		src[7] > 15 || crc32.ChecksumIEEE(src[6:8]) !=
		binary.LittleEndian.Uint32(src[8:]) {
		return 0, ErrCorrupt
	}
	check := src[7]
	pos := 12
	blocks := 0
	for {
		if pos >= len(src) {
			return 0, ErrCorrupt
		}
		if src[pos] == 0 {
			break // the index
		}
		n, err := d.block(src[pos:], check)
		if err != nil {
			return 0, err
		}
		pos += n
		blocks++
	}
	n, err := index(src[pos:], blocks)
	if err != nil {
		return 0, err
	}
	size := n
	pos += n
	if len(src)-pos < 12 {
		return 0, ErrCorrupt
	}
	f := src[pos : pos+12]
	if f[10] != 'Y' || f[11] != 'Z' || f[8] != 0 || f[9] != check ||
		crc32.ChecksumIEEE(f[4:10]) != binary.LittleEndian.Uint32(f) ||
		(int64(binary.LittleEndian.Uint32(f[4:]))+1)*4 != int64(size) {
		return 0, ErrCorrupt
	}
	return pos + 12, nil
}

// index checks the index of a stream and returns its length.
func index(src []byte, blocks int) (int, error) {
	pos := 1
	next := func() (uint64, bool) {
		v, n := uvarint(src[pos:])
		pos += n
		return v, n > 0
	}
	count, ok := next()
	if !ok || count != uint64(blocks) {
		return 0, ErrCorrupt
	}
	for range 2 * blocks {
		if _, ok := next(); !ok {
			return 0, ErrCorrupt
		}
	}
	for pos%4 != 0 {
		if pos >= len(src) || src[pos] != 0 {
			return 0, ErrCorrupt
		}
		pos++
	}
	if len(src)-pos < 4 || crc32.ChecksumIEEE(src[:pos]) !=
		binary.LittleEndian.Uint32(src[pos:]) {
		return 0, ErrCorrupt
	}
	return pos + 4, nil
}

func uvarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 9; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// checkSizes are the sizes of the check field by check ID.
var checkSizes = [16]int{0, 4, 4, 4, 8, 8, 8, 16, 16, 16, 32, 32, 32,
	64, 64, 64}

// block decodes one block and returns its length with padding and
// check.
func (d *decoder) block(src []byte, check byte) (int, error) {
	head := (int(src[0]) + 1) * 4
	if len(src) < head || crc32.ChecksumIEEE(src[:head-4]) !=
		binary.LittleEndian.Uint32(src[head-4:]) {
		return 0, ErrCorrupt
	}
	h := src[:head-4]
	flags := h[1]
	pos := 2
	for _, bit := range []byte{0x40, 0x80} { // optional sizes
		if flags&bit != 0 {
			_, n := uvarint(h[pos:])
			if n == 0 {
				return 0, ErrCorrupt
			}
			pos += n
		}
	}
	if flags&0x3f != 0 {
		return 0, ErrUnsupported
	}
	if len(h)-pos < 3 || h[pos] != 0x21 || h[pos+1] != 1 ||
		h[pos+2] > 40 {
		return 0, ErrUnsupported
	}
	start := len(d.out)
	n, err := d.lzma2(src[head:], start)
	if err != nil {
		return 0, err
	}
	end := head + n
	for end%4 != 0 {
		if end >= len(src) || src[end] != 0 {
			return 0, ErrCorrupt
		}
		end++
	}
	size := checkSizes[check]
	if len(src)-end < size {
		return 0, ErrCorrupt
	}
	sum := src[end : end+size]
	data := d.out[start:]
	ok := true
	switch check {
	case 1:
		ok = binary.LittleEndian.Uint32(sum) == crc32.ChecksumIEEE(data)
	case 4:
		ok = binary.LittleEndian.Uint64(sum) ==
			crc64.Checksum(data, crc64Tab)
	case 10:
		s := sha256.Sum256(data)
		ok = bytes.Equal(sum, s[:])
	}
	if !ok {
		return 0, ErrCorrupt
	}
	return end + size, nil
}

// lzma2 decodes the LZMA2 chunks of one block, whose output starts at
// d.out[start], and returns their length.
func (d *decoder) lzma2(src []byte, start int) (int, error) {
	var l lzma
	pos := 0
	dictStart := start
	needDict, needProps := true, true
	for {
		if pos >= len(src) {
			return 0, ErrCorrupt
		}
		c := src[pos]
		pos++
		if c == 0 {
			return pos, nil
		}
		if c < 0x80 { // uncompressed chunk
			if c > 2 || c == 2 && needDict || len(src)-pos < 2 {
				return 0, ErrCorrupt
			}
			n := int(binary.BigEndian.Uint16(src[pos:])) + 1
			pos += 2
			if len(src)-pos < n {
				return 0, ErrCorrupt
			}
			if c == 1 {
				dictStart, needDict = len(d.out), false
			}
			if len(d.out)+n > d.limit {
				return 0, ErrTooLarge
			}
			d.out = append(d.out, src[pos:pos+n]...)
			pos += n
			continue
		}
		if len(src)-pos < 4 {
			return 0, ErrCorrupt
		}
		out := int(c&0x1f)<<16 + int(binary.BigEndian.Uint16(src[pos:])) +
			1
		in := int(binary.BigEndian.Uint16(src[pos+2:])) + 1
		pos += 4
		reset := c >> 5 & 3
		if reset == 3 {
			dictStart, needDict = len(d.out), false
		}
		if needDict || reset < 2 && needProps {
			return 0, ErrCorrupt
		}
		if reset >= 2 {
			if pos >= len(src) || !l.props(src[pos]) {
				return 0, ErrCorrupt
			}
			pos++
			needProps = false
		}
		if reset >= 1 {
			l.reset()
		}
		if len(src)-pos < in {
			return 0, ErrCorrupt
		}
		if len(d.out)+out > d.limit {
			return 0, ErrTooLarge
		}
		var ok bool
		d.out, ok = l.chunk(src[pos:pos+in], d.out, dictStart, out)
		if !ok {
			return 0, ErrCorrupt
		}
		pos += in
	}
}
