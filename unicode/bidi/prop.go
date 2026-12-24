// Copyright 2016 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package bidi

// Properties provides access to BiDi properties of runes.
type Properties struct {
	entry uint8
	last  uint8
}

var trie = newBidiTrie(0)

// TODO: using this for bidirule reduces the running time by about 5%. Consider
// if this is worth exposing or if we can find a way to speed up the Class
// method.
//
// // CompactClass is like Class, but maps all of the BiDi control classes
// // (LRO, RLO, LRE, RLE, PDF, LRI, RLI, FSI, PDI) to the class Control.
// func (p Properties) CompactClass() Class {
// 	return Class(p.entry & 0x0F)
// }

// Class returns the Bidi class for p.
func (p Properties) Class() Class {
	c := Class(p.entry & 0x0F)
	if c == Control {
		c = controlByteToClass[p.last&0xF]
	}
	return c
}

// IsBracket reports whether the rune is a bracket.
func (p Properties) IsBracket() bool { return p.entry&0xF0 != 0 }

// IsOpeningBracket reports whether the rune is an opening bracket.
// IsBracket must return true.
func (p Properties) IsOpeningBracket() bool { return p.entry&openMask != 0 }

// TODO: find a better API and expose.
func (p Properties) reverseBracket(r rune) rune {
	return xorMasks[p.entry>>xorMaskShift] ^ r
}

var controlByteToClass = [16]Class{
	0xD: LRO, // U+202D LeftToRightOverride,
	0xE: RLO, // U+202E RightToLeftOverride,
	0xA: LRE, // U+202A LeftToRightEmbedding,
	0xB: RLE, // U+202B RightToLeftEmbedding,
	0xC: PDF, // U+202C PopDirectionalFormat,
	0x6: LRI, // U+2066 LeftToRightIsolate,
	0x7: RLI, // U+2067 RightToLeftIsolate,
	0x8: FSI, // U+2068 FirstStrongIsolate,
	0x9: PDI, // U+2069 PopDirectionalIsolate,
}

// LookupRune returns properties for r.
func LookupRune(r rune) (p Properties, size int) {
	// Keep clients of LookupString and LookupRune on the same lookup path.
	return LookupString(string(r))
}

// Bidi consumes one byte for an invalid continuation, even if the
// preceding bytes were valid. The general trie consumes the longest
// invalid subsequence. Keep the two public entry points consistent.

// Lookup returns properties for the first rune in s and the width in bytes of
// its encoding. The size will be 0 if s does not hold enough bytes to complete
// the encoding.
func Lookup(s []byte) (p Properties, sz int) {
	c := s[0]
	if c < 0x80 {
		return Properties{entry: bidiValues[c]}, 1
	}
	if c < 0xc2 || c >= 0xf8 {
		return Properties{}, 1
	}
	n := 2
	if c >= 0xe0 {
		n++
	}
	if c >= 0xf0 {
		n++
	}
	if len(s) < n {
		return Properties{}, 0
	}
	i := uint32(bidiLead[c&63])
	for j := 1; ; j++ {
		b := s[j]
		if b&0xc0 != 0x80 {
			return Properties{}, 1
		}
		if j+1 == n {
			p.entry = trie.lookupValue(i, b)
			if n == 3 {
				p.last = b
			}
			return p, n
		}
		i = uint32(bidiAt(i<<6 + uint32(b)))
	}
}

// LookupString returns properties for the first rune in s and the width in
// bytes of its encoding. The size will be 0 if s does not hold enough bytes to
// complete the encoding.
func LookupString(s string) (p Properties, sz int) {
	c := s[0]
	if c < 0x80 {
		return Properties{entry: bidiValues[c]}, 1
	}
	if c < 0xc2 || c >= 0xf8 {
		return Properties{}, 1
	}
	n := 2
	if c >= 0xe0 {
		n++
	}
	if c >= 0xf0 {
		n++
	}
	if len(s) < n {
		return Properties{}, 0
	}
	i := uint32(bidiLead[c&63])
	for j := 1; ; j++ {
		b := s[j]
		if b&0xc0 != 0x80 {
			return Properties{}, 1
		}
		if j+1 == n {
			p.entry = trie.lookupValue(i, b)
			if n == 3 {
				p.last = b
			}
			return p, n
		}
		i = uint32(bidiAt(i<<6 + uint32(b)))
	}
}
