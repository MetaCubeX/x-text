package triegen

import (
	"fmt"
	"strings"
)

// CompactIndex shares identical groups of eight non-ASCII trie indices.
// The 64 UTF-8 starter entries stay directly addressable.
func CompactIndex() Option {
	return func(b *builder) error {
		if len(b.Trie) != 1 {
			return fmt.Errorf("compact index requires one trie")
		}
		b.Paged = true
		return nil
	}
}

func (b *builder) indexTables() string {
	var lead [blockSize]uint8
	index := make([]uint16, len(b.IndexBlocks)*blockSize)
	for i, block := range b.IndexBlocks {
		for j, c := range block.children {
			if c != nil {
				n := b.Compactions[c.index.compaction].Offset + uint32(c.index.index)
				if n > 65535 {
					panic("trie index too large")
				}
				if i == rootBlockOffset {
					if n >= 256 {
						panic("trie lead index exceeds eight bits")
					}
					lead[j] = uint8(n)
				} else {
					index[i*blockSize+j] = uint16(n)
				}
			}
		}
	}
	var pages []uint8
	var data []uint16
	seen := map[[8]uint16]uint8{}
	for len(index) > 0 {
		p := [8]uint16(index[:8])
		n, ok := seen[p]
		if !ok {
			if len(seen) == 256 {
				panic("trie needs more than 256 pages")
			}
			n = uint8(len(seen))
			seen[p] = n
			data = append(data, p[:]...)
		}
		pages = append(pages, n)
		index = index[8:]
	}
	var out strings.Builder
	printTable(&out, b.Name+"Lead", lead[:])
	printTable(&out, b.Name+"Pages", pages)
	// Each page holds eight low bytes and, if needed, one byte with
	// the high bits. A single array access selects the entire page.
	width := 8
	for _, v := range data {
		if v >= 512 {
			panic("trie index exceeds nine bits")
		}
		if v >= 256 {
			width = 9
		}
	}
	fmt.Fprintf(&out, "\nvar %sIndex = [...][%d]uint8{\n", b.Name, width)
	for i := 0; i < len(data); i += 8 {
		var high byte
		fmt.Fprint(&out, "{")
		for j, v := range data[i : i+8] {
			fmt.Fprintf(&out, "%#x,", byte(v))
			high |= byte(v>>8) << j
		}
		if width == 9 {
			fmt.Fprintf(&out, "%#x,", high)
		}
		fmt.Fprintln(&out, "},")
	}
	fmt.Fprintln(&out, "}")
	b.Stats.NIndexBytes = len(pages) + width*len(seen) + len(lead)
	extra := ""
	if width == 9 {
		extra = " | uint16(p[8]>>j&1)<<8"
	}
	fmt.Fprintf(&out, `
func %[1]sAt(i uint32)uint16{
 p:=&%[1]sIndex[%[1]sPages[i>>3]]
 j:=i&7
 return uint16(p[j])%[2]s
}
`, b.Name, extra)
	return out.String()
}

func (b *builder) IndexAt(i string) string {
	if !b.Paged {
		return b.Name + "Index[" + i + "]"
	}
	return b.Name + "At(" + i + ")"
}
