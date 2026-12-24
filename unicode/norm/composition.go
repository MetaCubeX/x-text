// Copyright 2011 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package norm

import "unicode/utf8"

const (
	maxNonStarters = 30
	// The maximum number of characters needed for a buffer is
	// maxNonStarters + 1 for the starter + 1 for the GCJ
	maxBufferSize    = maxNonStarters + 2
	maxNFCExpansion  = 3  // NFC(0x1D160)
	maxNFKCExpansion = 18 // NFKC(0xFDFA)
	maxDecompBytes   = 12 // longest canonical decomposition in UTF-8

	maxByteBufferSize = utf8.UTFMax * maxBufferSize // 128
)

// ssState is used for reporting the segment state after inserting a rune.
// It is returned by streamSafe.next.
type ssState int

const (
	// Indicates a rune was successfully added to the segment.
	ssSuccess ssState = iota
	// Indicates a rune starts a new segment and should not be added.
	ssStarter
	// Indicates a rune caused a segment overflow and a CGJ should be inserted.
	ssOverflow
)

// streamSafe implements the policy of when a CGJ should be inserted.
type streamSafe uint8

// first inserts the first rune of a segment. It is a faster version of next if
// it is known p represents the first rune in a segment.
func (ss *streamSafe) first(p Properties) {
	*ss = streamSafe(p.nTrailingNonStarters())
}

// insert returns a ssState value to indicate whether a rune represented by p
// can be inserted.
func (ss *streamSafe) next(p Properties) ssState {
	if *ss > maxNonStarters {
		panic("streamSafe was not reset")
	}
	n := p.nLeadingNonStarters()
	if *ss += streamSafe(n); *ss > maxNonStarters {
		*ss = 0
		return ssOverflow
	}
	// The Stream-Safe Text Processing prescribes that the counting can stop
	// as soon as a starter is encountered. However, there are some starters,
	// like Jamo V and T, that can combine with other runes, leaving their
	// successive non-starters appended to the previous, possibly causing an
	// overflow. We will therefore consider any rune with a non-zero nLead to
	// be a non-starter. Note that it always hold that if nLead > 0 then
	// nLead == nTrail.
	if n == 0 {
		*ss = streamSafe(p.nTrailingNonStarters())
		return ssStarter
	}
	return ssSuccess
}

// backwards is used for checking for overflow and segment starts
// when traversing a string backwards. Users do not need to call first
// for the first rune. The state of the streamSafe retains the count of
// the non-starters loaded.
func (ss *streamSafe) backwards(p Properties) ssState {
	if *ss > maxNonStarters {
		panic("streamSafe was not reset")
	}
	c := *ss + streamSafe(p.nTrailingNonStarters())
	if c > maxNonStarters {
		return ssOverflow
	}
	*ss = c
	if p.nLeadingNonStarters() == 0 {
		return ssStarter
	}
	return ssSuccess
}

func (ss streamSafe) isMax() bool {
	return ss == maxNonStarters
}

// GraphemeJoiner is inserted after maxNonStarters non-starter runes.
const GraphemeJoiner = "\u034F"

type smallSegment struct {
	r     [maxBufferSize + maxNFKCExpansion]rune
	c     [maxBufferSize + maxNFKCExpansion]uint8
	nrune int
}

// Insert r in canonical combining class order.
func (s *smallSegment) push(r rune, cc uint8) {
	i := s.nrune
	for cc != 0 && i > 0 && s.c[i-1] > cc {
		s.r[i], s.c[i] = s.r[i-1], s.c[i-1]
		i--
	}
	s.r[i], s.c[i] = r, cc
	s.nrune++
}

func (s *smallSegment) add(r rune, p Properties, ft *formInfo) {
	if hangulBase <= r && r < hangulEnd {
		x := r - hangulBase
		s.push(jamoLBase+x/jamoVTCount, 0)
		s.push(jamoVBase+x%jamoVTCount/jamoTCount, 0)
		if t := x % jamoTCount; t != 0 {
			s.push(jamoTBase+t, 0)
		}
	} else if p.hasDecomposition() {
		var buf [maxDecompBytes]byte
		a := p.decomposition(ft.compat, buf[:0])
		for len(a) > 0 {
			x, n := utf8.DecodeRune(a)
			cc := p.tccc
			if n < len(a) {
				cc = canon(x, n).ccc
			}
			s.push(x, cc)
			a = a[n:]
		}
	} else {
		s.push(r, p.ccc)
	}
}

func (s *smallSegment) flush(dst []byte, compose bool) []byte {
	if compose {
		s.compose()
	}
	return s.write(dst)
}

func (s *smallSegment) compose() {
	recompMapOnce.Do(buildRecompMap)
	k, starter := 0, 0
	var last uint8
	for i := 0; i < s.nrune; i++ {
		b, c := s.r[i], s.c[i]
		if k != 0 && (last == 0 || last < c) {
			a := s.r[starter]
			if x := joinPair(a, b); x != 0 {
				s.r[starter] = x
				continue
			}
		}
		if c == 0 {
			starter = k
		}
		s.r[k] = b
		last = c
		k++
	}
	s.nrune = k
}

func (s *smallSegment) write(dst []byte) []byte {
	for _, r := range s.r[:s.nrune] {
		if r >= 0 {
			dst = utf8.AppendRune(dst, r)
		} else {
			for v := uint32(r); v != 0; v <<= 8 {
				dst = append(dst, byte(v>>24))
			}
		}
	}
	s.nrune = 0
	return dst
}
func joinPair(a, b rune) rune {
	switch {
	case jamoLBase <= a && a < jamoLEnd && jamoVBase <= b && b < jamoVEnd:
		return hangulBase + ((a-jamoLBase)*jamoVCount+b-jamoVBase)*jamoTCount
	case hangulBase <= a && a < hangulEnd && (a-hangulBase)%jamoTCount == 0 && jamoTBase < b && b < jamoTEnd:
		return a + b - jamoTBase
	}
	return recompMap[uint64(a)<<21|uint64(b)]
}

// reorderBuffer adds input and flush state for streams and iterators.
type reorderBuffer struct {
	smallSegment
	ss     streamSafe
	f      formInfo
	src    input
	nsrc   int
	out    []byte
	flushF func(*reorderBuffer) bool
}

func (rb *reorderBuffer) init(f Form, src []byte) {
	rb.f = *formTable[f]
	rb.src.setBytes(src)
	rb.nsrc = len(src)
	rb.ss = 0
}

func (rb *reorderBuffer) initString(f Form, src string) {
	rb.f = *formTable[f]
	rb.src.setString(src)
	rb.nsrc = len(src)
	rb.ss = 0
}

func (rb *reorderBuffer) setFlusher(out []byte, f func(*reorderBuffer) bool) {
	rb.out = out
	rb.flushF = f
}

// reset discards all characters from the buffer.
func (rb *reorderBuffer) reset() {
	rb.nrune = 0
}

func (rb *reorderBuffer) doFlush() bool {
	if rb.f.composing {
		rb.compose()
	}
	res := rb.flushF(rb)
	rb.reset()
	return res
}

func appendFlush(rb *reorderBuffer) bool           { rb.out = rb.write(rb.out); return true }
func (rb *reorderBuffer) flush(out []byte) []byte  { return rb.write(out) }
func (rb *reorderBuffer) flushCopy(buf []byte) int { return len(rb.write(buf[:0])) }

type insertErr int

const (
	iSuccess insertErr = -iota
	iShortDst
	iShortSrc
)

func (rb *reorderBuffer) insertFlush(src input, i int, info Properties) insertErr {
	if info.multiSegment() {
		var tmp [maxDecompBytes]byte
		return rb.insertDecomposed(info.decomposition(rb.f.compat, tmp[:0]))
	}
	r, _ := src.nextRune(i)
	rb.add(r, info, &rb.f)
	return iSuccess
}
func (rb *reorderBuffer) insertUnsafe(src input, i int, info Properties) {
	rb.insertFlush(src, i, info)
}
func (rb *reorderBuffer) insertDecomposed(d []byte) insertErr {
	for len(d) > 0 {
		r, sz := inputBytes(d).nextRune(0)
		p := rb.f.lookup(r, sz)
		sz = int(p.size)
		// Iter inserts a decomposed prefix for reordering only. It has no
		// flusher and returns the entire prefix from its own buffer.
		if rb.flushF != nil && p.BoundaryBefore() && rb.nrune > 0 && !rb.doFlush() {
			return iShortDst
		}
		rb.push(r, p.ccc)
		d = d[sz:]
	}
	return iSuccess
}
func (rb *reorderBuffer) insertCGJ() { rb.push(0x034f, 0) }

// For Hangul we combine algorithmically, instead of using tables.
const (
	hangulBase  = 0xAC00 // UTF-8(hangulBase) -> EA B0 80
	hangulBase0 = 0xEA
	hangulBase1 = 0xB0
	hangulBase2 = 0x80

	hangulEnd  = hangulBase + jamoLVTCount // UTF-8(0xD7A4) -> ED 9E A4
	hangulEnd0 = 0xED
	hangulEnd1 = 0x9E
	hangulEnd2 = 0xA4

	jamoLBase  = 0x1100 // UTF-8(jamoLBase) -> E1 84 00
	jamoLBase0 = 0xE1
	jamoLBase1 = 0x84
	jamoLEnd   = 0x1113
	jamoVBase  = 0x1161
	jamoVEnd   = 0x1176
	jamoTBase  = 0x11A7
	jamoTEnd   = 0x11C3

	jamoTCount   = 28
	jamoVCount   = 21
	jamoVTCount  = 21 * 28
	jamoLVTCount = 19 * 21 * 28
)

const hangulUTF8Size = 3

func isHangul(b []byte) bool {
	if len(b) < hangulUTF8Size {
		return false
	}
	b0 := b[0]
	if b0 < hangulBase0 {
		return false
	}
	b1 := b[1]
	switch {
	case b0 == hangulBase0:
		return b1 >= hangulBase1
	case b0 < hangulEnd0:
		return true
	case b0 > hangulEnd0:
		return false
	case b1 < hangulEnd1:
		return true
	}
	return b1 == hangulEnd1 && b[2] < hangulEnd2
}

func isHangulString(b string) bool {
	if len(b) < hangulUTF8Size {
		return false
	}
	b0 := b[0]
	if b0 < hangulBase0 {
		return false
	}
	b1 := b[1]
	switch {
	case b0 == hangulBase0:
		return b1 >= hangulBase1
	case b0 < hangulEnd0:
		return true
	case b0 > hangulEnd0:
		return false
	case b1 < hangulEnd1:
		return true
	}
	return b1 == hangulEnd1 && b[2] < hangulEnd2
}

// Caller must ensure len(b) >= 2.
func isJamoVT(b []byte) bool {
	// True if (rune & 0xff00) == jamoLBase
	return b[0] == jamoLBase0 && (b[1]&0xFC) == jamoLBase1
}

func isHangulWithoutJamoT(b []byte) bool {
	c, _ := utf8.DecodeRune(b)
	c -= hangulBase
	return c < jamoLVTCount && c%jamoTCount == 0
}

// decomposeHangul writes the decomposed Hangul to buf and returns the number
// of bytes written.  len(buf) should be at least 9.
func decomposeHangul(buf []byte, r rune) int {
	const JamoUTF8Len = 3
	r -= hangulBase
	x := r % jamoTCount
	r /= jamoTCount
	utf8.EncodeRune(buf, jamoLBase+r/jamoVCount)
	utf8.EncodeRune(buf[JamoUTF8Len:], jamoVBase+r%jamoVCount)
	if x != 0 {
		utf8.EncodeRune(buf[2*JamoUTF8Len:], jamoTBase+x)
		return 3 * JamoUTF8Len
	}
	return 2 * JamoUTF8Len
}
