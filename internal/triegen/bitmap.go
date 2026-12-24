package triegen

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// Bitmap stores 64 values as arithmetic runs. Each block has a bit
// marking each new run, a base offset, and a common step for all runs.
type Bitmap[T uint8 | uint16] struct {
	Name string
	// Stride is the unit of the step (8 for IDNA, 1 for normalization).
	Stride  uint16
	Palette bool // Index the 256 most frequent uint16 values by a byte.
	Saved   int  // Bytes saved by the optional palette after building all blocks.

	masks   []uint64
	offsets []uint16
	values  []T
}

// The upper three bits of the offset encode a step of 0 to 7 units.
func (c *Bitmap[T]) block(v []uint64) (uint16, uint64) {
	var step uint16
	if unit := uint64(c.Stride); unit != 0 {
		var counts [8]uint8
		for i := 1; i < len(v); i++ {
			d := v[i] - v[i-1]
			if d < 8*unit && d%unit == 0 {
				counts[d/unit]++
				if counts[d/unit] > counts[step] {
					step = uint16(d / unit)
				}
			}
		}
	}
	var mask uint64
	for i := 1; i < len(v); i++ {
		if v[i]-v[i-1] != uint64(step*c.Stride) {
			mask |= 1 << i
		}
	}
	return step, mask
}

// pack returns the encoded block header and only the values that
// would need to be appended to the shared table.
func (c *Bitmap[T]) pack(v []uint64) (uint64, uint16, []T) {
	step, mask := c.block(v)
	var run []T
	for i, x := range v {
		if uint64(T(x)) != x {
			panic("bitmap entry overflow")
		}
		if i == 0 || mask&(1<<i) != 0 {
			// Subtract the position here so the lookup need not find the run start.
			run = append(run, T(x-uint64(step*c.Stride)*uint64(i)))
		}
	}
	// Share identical sequences, including a suffix of a previous block.
	off := 0
	for ; off < len(c.values); off++ {
		j := 0
		for j < len(run) && off+j < len(c.values) && c.values[off+j] == run[j] {
			j++
		}
		if j == len(run) || off+j == len(c.values) {
			run = run[j:]
			break
		}
	}
	if off >= 1<<13 {
		return 0, 0, nil
	}
	// A completely shared block needs an empty but non-nil suffix.
	return mask, uint16(off) | step<<13, run
}

func (c *Bitmap[T]) Size(v []uint64) (int, bool) {
	_, _, run := c.pack(v)
	if run == nil {
		return 0, false
	}
	width := 1
	if ^T(0) > 255 {
		width = 2
	}
	return 10 + width*len(run), true
}

func (c *Bitmap[T]) Store(v []uint64) uint32 {
	mask, off, run := c.pack(v)
	c.values = append(c.values, run...)
	c.masks = append(c.masks, mask)
	c.offsets = append(c.offsets, off)
	return uint32(len(c.masks) - 1)
}

func (c *Bitmap[T]) Handler() string { return c.Name + "Lookup" }

func (c *Bitmap[T]) Print(w io.Writer) error {
	var out strings.Builder
	printTable(&out, c.Name+"Mask", c.masks)
	printTable(&out, c.Name+"Offset", c.offsets)
	if c.Palette {
		return c.printPalette(w, &out)
	}
	printTable(&out, c.Name+"Values", c.values)
	off, delta := "int(off)", ""
	if c.Stride != 0 {
		off, delta = "int(off&0x1fff)", fmt.Sprintf("+ (off>>13)*%d*uint16(b&63)", c.Stride)
	}
	fmt.Fprintf(&out, `
func %[1]sLookup(n uint32,b byte) %[2]T {
 off:=%[1]sOffset[n]
 // Discard run starts after b and count the rest.
 i:=%[3]s+bits.OnesCount64(%[1]sMask[n]<<(^b&63))
 return %[1]sValues[i]%[4]s
}
`, c.Name, T(0), off, delta)
	_, err := io.WriteString(w, out.String())
	return err
}

func printTable[T uint8 | uint16 | uint64](w io.Writer, name string, v []T) {
	fmt.Fprintf(w, "\nvar %s = [...]%T{\n", name, T(0))
	for i, x := range v {
		if i != 0 && i%8 == 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%#x,", x)
	}
	fmt.Fprintln(w, "\n}")
}

// Give the 256 most frequent entries short codes. Ties follow the
// order of first occurrence, keeping generated tables reproducible.
// For any other entry keep the low byte in place and store the high
// byte separately. A bit per entry and a base per word give its rank.
func (c *Bitmap[T]) printPalette(w io.Writer, out *strings.Builder) error {
	count := make(map[T]int)
	var palette []T
	for _, v := range c.values {
		if count[v] == 0 {
			palette = append(palette, v)
		}
		count[v]++
	}
	if len(palette) < 256 || c.Stride == 0 || ^T(0) <= 255 {
		return fmt.Errorf("%s: palette requires strided 16-bit values with at least 256 distinct entries", c.Name)
	}
	sort.SliceStable(palette, func(i, j int) bool { return count[palette[i]] > count[palette[j]] })
	palette = palette[:256]
	codes := make(map[T]byte)
	for i, v := range palette {
		codes[v] = byte(i)
	}
	tags := make([]byte, len(c.values))
	extra := make([]uint64, (len(tags)+63)/64)
	base := make([]uint16, len(extra))
	var high []byte
	for i, v := range c.values {
		if i%64 == 0 {
			base[i/64] = uint16(len(high))
		}
		if code, ok := codes[v]; ok {
			tags[i] = code
			continue
		}
		tags[i] = byte(v)
		high = append(high, byte(uint16(v)>>8))
		extra[i/64] |= 1 << (i % 64)
	}
	c.Saved = len(tags) - 2*len(palette) - len(high) - 10*len(extra)
	printTable(out, c.Name+"Palette", palette)
	printTable(out, c.Name+"Tags", tags)
	printTable(out, c.Name+"High", high)
	printTable(out, c.Name+"Extra", extra)
	printTable(out, c.Name+"Base", base)
	fmt.Fprintf(out, `
func %[1]sLookup(n uint32,b byte)uint16{
 off:=%[1]sOffset[n]
 i:=int(off&0x1fff)+bits.OnesCount64(%[1]sMask[n]<<(^b&63))
 tag:=%[1]sTags[i]
 // The sign bit selects a literal. Count earlier literals in this word.
 extra:=%[1]sExtra[i/64] << (^i&63)
 var v uint16
 if int64(extra)>=0 {v=%[1]sPalette[tag]}else{
  j:=int(%[1]sBase[i/64])+bits.OnesCount64(extra<<1)
  v=uint16(tag)|uint16(%[1]sHigh[j])<<8
 }
 return v+(off>>13)*%[2]d*uint16(b&63)
}
`, c.Name, c.Stride)
	_, err := io.WriteString(w, out.String())
	return err
}
