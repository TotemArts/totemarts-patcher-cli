package vcdiff

import (
	"errors"
	"fmt"
	"io"
)

var (
	// ErrCorrupt is returned (wrapped) when the patch is malformed or doesn't match the source.
	ErrCorrupt = errors.New("corrupt or invalid patch")
	// ErrUnsupported is returned (wrapped) when the patch uses a valid feature this decoder
	// doesn't implement.
	ErrUnsupported = errors.New("unsupported patch feature")
)

func corruptf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
}

func unsupportedf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUnsupported}, args...)...)
}

// Header indicator bits (RFC 3284 section 4.1, VCD_APPHEADER is an xdelta3 extension).
const (
	vcdDecompress = 0x01
	vcdCodeTable  = 0x02
	vcdAppHeader  = 0x04
)

// Window indicator bits (RFC 3284 section 4.2, VCD_ADLER32 is an xdelta3 extension).
const (
	vcdSource  = 0x01
	vcdTarget  = 0x02
	vcdAdler32 = 0x04
)

// Secondary compressor IDs used by xdelta3. Only LZMA is supported.
const (
	secondaryDJW  = 1
	secondaryLZMA = 2
	secondaryFGK  = 16
)

// Number of sections per window, in the order they appear: data, instructions, addresses.
// Bit i of the delta indicator tells whether section i is secondary compressed.
const numSections = 3

var sectionNames = [numSections]string{"data", "instructions", "addresses"}

// maxWindowSize limits the size of a target window and of each decoded section to keep memory use
// bounded on bad input. xdelta3's own hard limit for window sizes is 64 MiB (XD3_HARDMAXWINSIZE).
const maxWindowSize = 1 << 26

// Maximum length of a base-128 integer encoding a 64 bit value.
const maxVarintLen = 10

// sectionInfo describes where a section's bytes are located in the patch.
type sectionInfo struct {
	// Offset and length of the section bytes in the patch. For compressed sections this excludes
	// the leading uncompressed size.
	off, len int64
	// Whether the section is secondary compressed.
	compressed bool
	// Size of the section after decompression (equal to len if not compressed).
	size uint64
}

// windowInfo describes one window of the patch, as found by indexPatch.
type windowInfo struct {
	indicator byte
	// Source segment length and position, only meaningful if indicator has vcdSource.
	srcLen, srcPos uint64
	targetLen      uint64
	adler32        uint32
	sections       [numSections]sectionInfo
}

// patchIndex is the result of a scan over all headers in a patch.
type patchIndex struct {
	secondaryID int // -1 if none.
	windows     []windowInfo
}

// cursor is a small buffered reader over an io.ReaderAt that supports skipping ahead cheaply.
// It's used to read headers without reading the section data in between.
type cursor struct {
	r      io.ReaderAt
	size   int64
	off    int64
	buf    []byte
	bufOff int64
	store  [512]byte
}

func (c *cursor) readByte() (byte, error) {
	if c.off >= c.size {
		return 0, corruptf("unexpected end of patch at offset %d", c.off)
	}
	if c.off < c.bufOff || c.off >= c.bufOff+int64(len(c.buf)) {
		n := int64(len(c.store))
		if rem := c.size - c.off; rem < n {
			n = rem
		}
		read, err := c.r.ReadAt(c.store[:n], c.off)
		if int64(read) < n {
			if err == nil || err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return 0, fmt.Errorf("failed to read patch at offset %d: %w", c.off, err)
		}
		c.buf = c.store[:n]
		c.bufOff = c.off
	}
	b := c.buf[c.off-c.bufOff]
	c.off++
	return b, nil
}

func (c *cursor) varint() (uint64, error) {
	var v uint64
	for i := 0; i < maxVarintLen; i++ {
		b, err := c.readByte()
		if err != nil {
			return 0, err
		}
		if v > (1<<64-1)>>7 {
			return 0, corruptf("integer overflow at offset %d", c.off)
		}
		v = v<<7 | uint64(b&0x7f)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, corruptf("integer too long at offset %d", c.off)
}

func (c *cursor) skip(n uint64) error {
	if n > uint64(c.size-c.off) {
		return corruptf("length %d at offset %d runs past end of patch", n, c.off)
	}
	c.off += int64(n)
	return nil
}

// indexPatch reads the file header and all window headers of a patch, without reading section
// contents (except the uncompressed sizes at the start of compressed sections).
func indexPatch(patch io.ReaderAt, patchSize int64, sourceSize int64, haveSource bool) (*patchIndex, error) {
	c := &cursor{r: patch, size: patchSize}
	idx := &patchIndex{secondaryID: -1}

	var magic [4]byte
	for i := range magic {
		b, err := c.readByte()
		if err != nil {
			return nil, err
		}
		magic[i] = b
	}
	if magic[0] != 0xD6 || magic[1] != 0xC3 || magic[2] != 0xC4 {
		return nil, corruptf("not a VCDIFF/xdelta3 file (bad magic %x)", magic[:3])
	}
	if magic[3] != 0 {
		return nil, unsupportedf("VCDIFF version %d", magic[3])
	}

	hdrIndicator, err := c.readByte()
	if err != nil {
		return nil, err
	}
	if hdrIndicator&^(vcdDecompress|vcdCodeTable|vcdAppHeader) != 0 {
		return nil, corruptf("invalid header indicator 0x%02x", hdrIndicator)
	}
	if hdrIndicator&vcdDecompress != 0 {
		id, err := c.readByte()
		if err != nil {
			return nil, err
		}
		idx.secondaryID = int(id)
	}
	if hdrIndicator&vcdCodeTable != 0 {
		return nil, unsupportedf("custom code table")
	}
	if hdrIndicator&vcdAppHeader != 0 {
		n, err := c.varint()
		if err != nil {
			return nil, err
		}
		if err := c.skip(n); err != nil {
			return nil, err
		}
	}

	for c.off < c.size {
		w, err := indexWindow(c, idx.secondaryID, sourceSize, haveSource)
		if err != nil {
			return nil, fmt.Errorf("window %d: %w", len(idx.windows), err)
		}
		idx.windows = append(idx.windows, w)
	}
	return idx, nil
}

func indexWindow(c *cursor, secondaryID int, sourceSize int64, haveSource bool) (w windowInfo, err error) {
	if w.indicator, err = c.readByte(); err != nil {
		return w, err
	}
	if w.indicator&^(vcdSource|vcdTarget|vcdAdler32) != 0 {
		return w, corruptf("invalid window indicator 0x%02x", w.indicator)
	}
	switch w.indicator & (vcdSource | vcdTarget) {
	case vcdSource | vcdTarget:
		return w, corruptf("window has both VCD_SOURCE and VCD_TARGET set")
	case vcdTarget:
		return w, unsupportedf("copying from earlier target data (VCD_TARGET)")
	case vcdSource:
		if w.srcLen, err = c.varint(); err != nil {
			return w, err
		}
		if w.srcPos, err = c.varint(); err != nil {
			return w, err
		}
		if !haveSource {
			return w, corruptf("patch needs a source file but none was given")
		}
		if w.srcPos > uint64(sourceSize) || w.srcLen > uint64(sourceSize)-w.srcPos {
			return w, corruptf("source segment [%d, +%d) is outside the source file of size %d",
				w.srcPos, w.srcLen, sourceSize)
		}
	}

	deltaLen, err := c.varint()
	if err != nil {
		return w, err
	}
	deltaStart := c.off

	if w.targetLen, err = c.varint(); err != nil {
		return w, err
	}
	if w.targetLen > maxWindowSize {
		return w, corruptf("target window size %d exceeds maximum %d", w.targetLen, maxWindowSize)
	}
	deltaIndicator, err := c.readByte()
	if err != nil {
		return w, err
	}
	if deltaIndicator&^0x07 != 0 {
		return w, corruptf("invalid delta indicator 0x%02x", deltaIndicator)
	}
	if deltaIndicator != 0 {
		switch secondaryID {
		case secondaryLZMA:
		case -1:
			return w, corruptf("sections are compressed but no secondary compressor is set")
		case secondaryDJW:
			return w, unsupportedf("DJW secondary compression")
		case secondaryFGK:
			return w, unsupportedf("FGK secondary compression")
		default:
			return w, unsupportedf("secondary compressor %d", secondaryID)
		}
	}

	var lens [numSections]uint64
	for i := range lens {
		if lens[i], err = c.varint(); err != nil {
			return w, err
		}
	}
	if w.indicator&vcdAdler32 != 0 {
		for i := 0; i < 4; i++ {
			b, err := c.readByte()
			if err != nil {
				return w, err
			}
			w.adler32 = w.adler32<<8 | uint32(b)
		}
	}

	for i := range w.sections {
		s := &w.sections[i]
		start := c.off
		if err := c.skip(lens[i]); err != nil {
			return w, fmt.Errorf("%s section: %w", sectionNames[i], err)
		}
		s.off, s.len, s.size = start, int64(lens[i]), lens[i]
		if deltaIndicator&(1<<i) != 0 {
			// Compressed sections start with their uncompressed size.
			sc := &cursor{r: c.r, size: start + s.len, off: start}
			if s.size, err = sc.varint(); err != nil {
				return w, fmt.Errorf("%s section size: %w", sectionNames[i], err)
			}
			s.compressed = true
			s.len -= sc.off - start
			s.off = sc.off
		}
		if s.size > maxWindowSize {
			return w, corruptf("%s section size %d exceeds maximum %d", sectionNames[i], s.size, maxWindowSize)
		}
	}

	if uint64(c.off-deltaStart) != deltaLen {
		return w, corruptf("delta encoding length is %d but window contents are %d bytes",
			deltaLen, c.off-deltaStart)
	}
	return w, nil
}
