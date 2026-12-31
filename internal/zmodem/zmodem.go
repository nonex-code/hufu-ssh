// Package zmodem speaks the ZMODEM file transfer protocol: the one the
// classic Linux commands sz (send) and rz (receive) speak, and the one a SSH
// client has to answer on the very same byte stream the terminal draws from.
//
// The package is the protocol only — no window, no files chosen by the user:
// bytes go out through Params.Write and come in through Session.Feed, and the
// caller decides where a received file goes (Save) and which files are sent
// (File). internal/gui wires it to the terminal (termzmodem.go).
//
// What is implemented is the path rz and sz actually take by default: ZMODEM
// with 16-bit CRCs and hex headers, binary ZDATA subpackets, one file after
// another, the sender's ZFILE name block, ZEOF/ZFIN, and the CAN*5 abort.
// Frame layout, escape rules, CRC chains and the ZFILE name block follow
// lrzsz (zm.c, lsz.c, lrz.c) byte for byte.
package zmodem

import (
	"hash/crc32"
)

// The protocol's bytes (lrzsz src/zmodem.h).
const (
	zpad   = '*'
	zdle   = 0x18 // CAN: the escape byte
	zbin   = 'A'  // binary header, 16-bit CRC
	zhex   = 'B'  // hex header
	zbin32 = 'C'  // binary header, 32-bit CRC

	xon  = 0x11
	xoff = 0x13
	can  = 0x18 // == zdle: five of them in a row abort the session

	// Frame types.
	zrqinit    = 0  // request receive init (a sender saying hello)
	zrinit     = 1  // receive init (a receiver ready for a file)
	zsinits    = 2  // send init (optional, carries the attention string)
	zack       = 3  // acknowledge
	zfile      = 4  // file name block follows
	zskip      = 5  // skip this file
	znak       = 6  // last block was garbled
	zabort     = 7  // abort the batch
	zfin       = 8  // finish the session
	zrpos      = 9  // resume data transmission at this position
	zdata      = 10 // data subpackets follow
	zeof       = 11 // end of file
	zferr      = 12 // fatal error
	zcrc       = 13 // file CRC request
	zchallenge = 14
	zcompl     = 15
	zcan       = 16
	zfreecnt   = 17
	zcommand   = 18
	zstderr    = 19

	// Data subpacket end markers (the byte after ZDLE that ends a block).
	zcrce = 'h' // end of frame, a header follows
	zcrcg = 'i' // frame continues, no acknowledgement wanted
	zcrcq = 'j' // frame continues, ZACK wanted
	zcrcw = 'k' // end of frame, ZACK wanted

	// The two ancient run-length escapes.
	zrub0 = 'l' // translates to 0x7f
	zrub1 = 'm' // translates to 0xff

	// ZRINIT capability bits.
	canfdx  = 0x01 // full duplex: the receiver can send while receiving
	canovio = 0x02 // the receiver can take data while doing I/O
	canbrk  = 0x04 // the receiver can send a break
	canfc32 = 0x20 // the receiver can take 32-bit frame checks
	escesc  = 0x40 // the receiver wants control characters escaped

	// ZFILE transfer mode bits (the ZF0 byte of a ZFILE header).
	zcbin = 1 // binary transfer
)

// frame is one ZMODEM header: a type and four bytes that mean a position, a
// set of flags or a capability word depending on the type.
type frame struct {
	typ byte
	hdr [4]byte
}

func (f frame) pos() uint32 {
	return uint32(f.hdr[0]) | uint32(f.hdr[1])<<8 | uint32(f.hdr[2])<<16 | uint32(f.hdr[3])<<24
}

func mkframe(typ byte, pos uint32) frame {
	return frame{typ: typ, hdr: [4]byte{byte(pos), byte(pos >> 8), byte(pos >> 16), byte(pos >> 24)}}
}

// crctab is the CRC-16/CCITT table of ZMODEM (lrzsz crctab.c).
var crctab [256]uint16

func init() {
	for i := range crctab {
		c := uint16(i) << 8
		for j := 0; j < 8; j++ {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
		crctab[i] = c
	}
}

// crc16 chains one byte into a CRC-16 the way lrzsz's updcrc macro does.
func crc16(crc uint16, b byte) uint16 {
	return crctab[byte(crc>>8)] ^ crc<<8 ^ uint16(b)
}

// crc32step chains one byte into a CRC-32 (the reflected 0xedb88320 form the
// protocol uses, the same table Go's hash/crc32 carries).
func crc32step(crc uint32, b byte) uint32 {
	return crc32.IEEETable[byte(crc)^b] ^ crc>>8
}

// escape reports whether b has to be sent as ZDLE + (b^0x40). This is the
// classic set: the escape byte itself, the flow-control characters and the
// ones that cancel a line, plus CR (which rz/sz escape when they follow '@' —
// escaping it always is accepted by the same rule).
func escape(b byte) bool {
	switch b {
	case zdle, xon, xoff, xon | 0x80, xoff | 0x80, 0x10, 0x90, '\r', 0x8d:
		return true
	}
	return false
}

// appendEsc appends b, escaped when the protocol says so.
func appendEsc(dst []byte, b byte) []byte {
	if escape(b) {
		return append(dst, zdle, b^0x40)
	}
	return append(dst, b)
}

// hexHeader builds a hex header: two ZPADs, ZDLE, ZHEX, the type, the four
// header bytes and the CRC-16 as lowercase hex digits, then CR and LF with
// the high bit set, then an XON — except on ZFIN and ZACK (lrzsz zshhdr).
func hexHeader(f frame) []byte {
	const digits = "0123456789abcdef"
	b := make([]byte, 0, 32)
	b = append(b, zpad, zpad, zdle, zhex)
	put := func(v byte) { b = append(b, digits[v>>4], digits[v&0x0f]) }
	crc := crc16(0, f.typ&0x7f)
	put(f.typ & 0x7f)
	for _, h := range f.hdr {
		put(h)
		crc = crc16(crc, h)
	}
	crc = crc16(crc16(crc, 0), 0)
	put(byte(crc >> 8))
	put(byte(crc))
	b = append(b, '\r', '\n'|0x80)
	if f.typ != zfin && f.typ != zack {
		b = append(b, xon)
	}
	return b
}

// binHeader builds a binary header with a 16-bit CRC: one ZPAD, ZDLE, ZBIN,
// then the type, the four header bytes and the CRC, escaped (lrzsz zsbhdr
// with Crc32t clear).
func binHeader(f frame) []byte {
	b := make([]byte, 0, 20)
	b = append(b, zpad, zdle, zbin)
	crc := crc16(0, f.typ)
	b = appendEsc(b, f.typ)
	for _, h := range f.hdr {
		b = appendEsc(b, h)
		crc = crc16(crc, h)
	}
	crc = crc16(crc16(crc, 0), 0)
	b = appendEsc(b, byte(crc>>8))
	b = appendEsc(b, byte(crc))
	return b
}

// dataBlock builds one data subpacket (lrzsz zsdata): the escaped data, ZDLE
// and the end marker, then the CRC-16 of both (escaped), then an XON when the
// block ends with ZCRCW.
func dataBlock(data []byte, end byte) []byte {
	b := make([]byte, 0, len(data)+16)
	crc := uint16(0)
	for _, c := range data {
		b = appendEsc(b, c)
		crc = crc16(crc, c)
	}
	b = append(b, zdle, end)
	crc = crc16(crc, end)
	crc = crc16(crc16(crc, 0), 0)
	b = appendEsc(b, byte(crc>>8))
	b = appendEsc(b, byte(crc))
	if end == zcrcw {
		b = append(b, xon)
	}
	return b
}

// frameBytes is a header in the form we send it: hex for the handshake frames
// (that is what keeps the peer on 16-bit CRCs), binary for ZDATA and ZFILE,
// which carry data behind them.
func frameBytes(f frame) []byte {
	switch f.typ {
	case zdata, zfile, zsinits, zstderr:
		return binHeader(f)
	}
	return hexHeader(f)
}
