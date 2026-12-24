// Copyright 2011 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package norm

import (
	"encoding/binary"
	"math/bits"
	"unicode/utf8"
)

// The low bit of aux marks a canonical decomposition. Otherwise index is
// an offset into compatDecomps, with zero reserved for no decomposition.
const canonical = 1

func (p Properties) multiSegment() bool { return p.aux&2 != 0 }

// Decomposition returns the decomposition for the underlying rune
// or nil if there is none.
func (p Properties) Decomposition() []byte {
	// Let callers that consume the result locally keep the buffer on the stack.
	var dst []byte
	if p.aux&canonical != 0 {
		dst = make([]byte, 0, maxDecompBytes)
	}
	return p.decomposition(&compatDecomps, dst)
}

func (p Properties) decomposition(compat *[len(compatDecomps)]byte, dst []byte) []byte {
	if p.aux&canonical == 0 {
		if p.index == 0 {
			return nil
		}
		i := uint32(p.index)
		end := i + 2 + uint32(compat[i+1])
		return compat[i+2 : end : end]
	}
	r := rune(p.index) | rune(p.aux>>3)<<16
	if p.isYesC() || p.combinesBackward() {
		return splitPair(dst, r, p.nTrailingNonStarters())
	}
	lo, hi := 0, len(singletons)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if singletons[m]>>14 > uint32(r) {
			hi = m
		} else {
			lo = m + 1
		}
	}
	a := singletons[lo-1]
	n := (a >> 11) & 7
	i := (a & 2047) + (uint32(r)-a>>14)*n
	for j := i; j < i+n; j++ {
		r := rune(singles[j]) | rune(planes[j/4]>>((j%4)*2)&3)<<16
		dst = utf8.AppendRune(dst, r)
	}
	return dst
}

func pairAt(i int) (uint64, rune) {
	e := binary.BigEndian.Uint64([]byte(nfcPairs[i*8 : i*8+8]))
	if !oldPairs {
		return e >> 21, rune(e & 0x1fffff)
	}
	const first = len(nfcPairs)/8 - len(nfcHigh)/2
	a, b := e>>48, e>>32&0xffff
	if i >= first {
		j := (i - first) * 2
		a |= uint64(nfcHigh[j]) << 16
		b |= uint64(nfcHigh[j+1]) << 16
	}
	return a<<21 | b, rune(uint32(e))
}

func buildRecompMap() {
	const n = len(nfcPairs) / 8
	recompMap = make(map[uint64]rune, n)
	for i := 0; i < n; i++ {
		pair, r := pairAt(i)
		recompMap[pair] = r
	}
}

// splitPair expands a reversible canonical decomposition. Both table
// formats are ordered by composed rune and use its low 21 bits as the key.
// Only the first rune in a pair can require further decomposition.
// The trailing non-starter count bounds the number of splits (checked
// by maketables). It can be higher if the first rune has a compatibility
// decomposition, so a lookup can still miss.
func splitPair(dst []byte, r rune, remaining uint8) []byte {
	lo, hi := 0, len(nfcPairs)/8
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		v := rune(binary.BigEndian.Uint32([]byte(nfcPairs[m*8+4:m*8+8])) & 0x1fffff)
		if v == r {
			pair, _ := pairAt(m)
			a := rune(pair >> 21)
			if remaining > 1 {
				dst = splitPair(dst, a, remaining-1)
			} else {
				dst = utf8.AppendRune(dst, a)
			}
			return utf8.AppendRune(dst, rune(pair&0x1fffff))
		}
		if v < r {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return utf8.AppendRune(dst, r)
}

func (b input) nextRune(i int) (rune, int) {
	var r rune
	var n, length int
	if b.bytes == nil {
		r, n = utf8.DecodeRuneInString(b.str[i:])
		length = len(b.str) - i
	} else {
		r, n = utf8.DecodeRune(b.bytes[i:])
		length = len(b.bytes) - i
	}
	if r != utf8.RuneError || n != 1 {
		return r, n
	}
	c := b._byte(i)
	if c < 0xc2 || c >= 0xf8 {
		return rune(uint32(c) << 24), 1
	}
	want := 2
	if c >= 0xe0 {
		want++
	}
	if c >= 0xf0 {
		want++
	}
	if length < want {
		return rune(uint32(c) << 24), 0
	}
	for n < want && b._byte(i+n)&0xc0 == 0x80 {
		n++
	}
	var raw uint32
	for k := 0; k < n; k++ {
		raw |= uint32(b._byte(i+k)) << uint(24-k*8)
	}
	return rune(raw), n
}

func prop(word uint32, sz int, r uint32) Properties {
	p := Properties{size: uint8(sz), ccc: uint8(word) & 63, tccc: uint8(word>>6) & 63, nLead: uint8(word>>12) & 3, flags: qcInfo(word>>14) & 63}
	if p.hasDecomposition() {
		p.index = uint16(r)
		p.aux = uint8((r>>16)<<3) | uint8(word>>24)&7
	}
	return p
}

func canon(r rune, sz int) Properties {
	if sz == 0 {
		return Properties{flags: 0x80, size: 1}
	}
	if r < 0 {
		return Properties{size: uint8(sz)}
	}
	if r < 128 {
		return Properties{size: 1, flags: qcInfo(nfcASCII[r])}
	}
	if hangulBase <= r && r < hangulEnd {
		f := qcInfo(6)
		if (r-hangulBase)%jamoTCount == 0 {
			f = 37
		}
		return Properties{size: 3, flags: f}
	}
	if int(r) >= len(pages)*512 {
		return Properties{size: uint8(sz)}
	}
	i := int(pages[r>>9])
	if i == 0 {
		return Properties{size: uint8(sz)}
	}
	lo, hi := i, i+int(ends[i])+1
	for lo+1 < hi {
		m := int(uint(lo+hi) >> 1)
		if ends[m]>>7 < uint16(r&511) {
			lo = m
		} else {
			hi = m
		}
	}
	return prop(nfcMeta[ends[hi]&127]|canonical<<24, sz, uint32(r))
}

func (ft *formInfo) info(b input, i int) Properties { return ft.lookup(b.nextRune(i)) }

func lookupInfoNFKC(r rune, n int) Properties {
	if uint(r) < uint(len(extraPages))*64 {
		if p := extraPages[r>>6]; p != 0 {
			mask := extraMask[p]
			bit := uint64(1) << uint(r&63)
			if mask&bit != 0 {
				index := extraIndex[int(extraOffset[p])+bits.OnesCount64(mask&(bit-1))]
				return prop(extraMeta[compatDecomps[index]], n, uint32(index))
			}
		}
	}
	return canon(r, n)
}

func (f Form) Properties(s []byte) Properties {
	if f == NFC || f == NFD {
		return canon(inputBytes(s).nextRune(0))
	}
	return lookupInfoNFKC(inputBytes(s).nextRune(0))
}

func (f Form) PropertiesString(s string) Properties {
	if f == NFC || f == NFD {
		return canon(inputString(s).nextRune(0))
	}
	return lookupInfoNFKC(inputString(s).nextRune(0))
}
