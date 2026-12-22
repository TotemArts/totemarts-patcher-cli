// Package vcdiff decodes VCDIFF (RFC 3284) patches as produced by xdelta3, including xdelta3's
// extensions: application headers, per-window Adler-32 checksums and LZMA secondary compression.
//
// Not supported, as xdelta3 doesn't produce them by default: custom code tables, VCD_TARGET windows
// and the DJW/FGK secondary compressors.
package vcdiff

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/adler32"
	"io"

	"github.com/ulikunitz/xz"
)

// Decode applies a patch and writes the resulting file to out.
//
// source is the file the patch was made against, or nil for patches made without a source
// (xdelta3 -e without -s). Output is written one window at a time, a window is at most 64 MiB but
// for xdelta3's defaults usually 8 MiB.
func Decode(
	ctx context.Context,
	source io.ReaderAt,
	sourceSize int64,
	patch io.ReaderAt,
	patchSize int64,
	out io.Writer,
) error {
	idx, err := indexPatch(patch, patchSize, sourceSize, source != nil)
	if err != nil {
		return err
	}

	d := decoder{patch: patch, source: source}
	if err := d.openSecondary(idx); err != nil {
		return err
	}

	for i := range idx.windows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := d.decodeWindow(&idx.windows[i]); err != nil {
			return fmt.Errorf("window %d: %w", i, err)
		}
		if _, err := out.Write(d.target); err != nil {
			return err
		}
	}
	return nil
}

// maxDictSize limits the LZMA dictionary size a patch can declare (the largest xz preset uses 64 MiB).
const maxDictSize = 64 << 20

type decoder struct {
	patch  io.ReaderAt
	source io.ReaderAt

	// One LZMA stream per section type. xdelta3 runs a single LZMA stream per section type through
	// the whole file and flushes it at the end of each window, so a window's compressed section
	// continues the stream where the previous window's section ended.
	secondary [numSections]io.Reader

	// Buffers reused between windows.
	sectionBufs [numSections][]byte
	target      []byte
	cache       addressCache
}

// openSecondary sets up the decompressors for compressed sections. Each one reads the compressed
// parts of all windows' sections of its type, as one continuous stream.
func (d *decoder) openSecondary(idx *patchIndex) error {
	for i := 0; i < numSections; i++ {
		var parts []io.Reader
		for _, w := range idx.windows {
			if s := w.sections[i]; s.compressed {
				parts = append(parts, io.NewSectionReader(d.patch, s.off, s.len))
			}
		}
		if len(parts) == 0 {
			continue
		}
		// xdelta3 uses 256 KiB dictionaries, the limit only guards against absurd allocations.
		cfg := xz.ReaderConfig{SingleStream: true, DictCap: maxDictSize}
		r, err := cfg.NewReader(bufio.NewReaderSize(io.MultiReader(parts...), 64<<10))
		if err != nil {
			return corruptf("failed to start LZMA decoder for %s sections: %v", sectionNames[i], err)
		}
		d.secondary[i] = r
	}
	return nil
}

// loadSection reads (and if needed decompresses) a section into a reusable buffer.
func (d *decoder) loadSection(i int, s sectionInfo) ([]byte, error) {
	if uint64(cap(d.sectionBufs[i])) < s.size {
		d.sectionBufs[i] = make([]byte, s.size)
	}
	buf := d.sectionBufs[i][:s.size]
	if s.compressed {
		if _, err := io.ReadFull(d.secondary[i], buf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, corruptf("LZMA stream for %s sections ended early", sectionNames[i])
			}
			return nil, corruptf("failed to decompress %s section: %v", sectionNames[i], err)
		}
		return buf, nil
	}
	if err := readFullAt(d.patch, buf, s.off); err != nil {
		return nil, fmt.Errorf("failed to read %s section: %w", sectionNames[i], err)
	}
	return buf, nil
}

// readFullAt is ReaderAt.ReadAt, but treats reaching the end of the file early as an error.
//
// There's deliberately no caching here: benchmarks showed plain reads (served from the OS page
// cache) beat a block cache, because xdelta3 often emits many small copies from all over the source.
func readFullAt(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("reading %d bytes at offset %d: %w", len(p), off, err)
}

func (d *decoder) decodeWindow(w *windowInfo) error {
	var secs [numSections]section
	for i := range secs {
		buf, err := d.loadSection(i, w.sections[i])
		if err != nil {
			return err
		}
		secs[i] = section{buf: buf}
	}
	data, inst, addrs := &secs[0], &secs[1], &secs[2]

	if uint64(cap(d.target)) < w.targetLen {
		d.target = make([]byte, 0, w.targetLen)
	}
	target := d.target[:0]
	d.cache.reset()

	var srcLen uint64
	if w.indicator&vcdSource != 0 {
		srcLen = w.srcLen
	}

	for inst.remaining() > 0 {
		op, _ := inst.readByte()
		for _, h := range defaultCodeTable[op] {
			if h.typ == instNoop {
				continue
			}
			size := uint64(h.size)
			if size == 0 {
				var err error
				if size, err = inst.readVarint(); err != nil {
					return err
				}
			}
			if size > w.targetLen-uint64(len(target)) {
				return corruptf("instruction of size %d overflows target window", size)
			}

			switch h.typ {
			case instAdd:
				b, err := data.take(size)
				if err != nil {
					return err
				}
				target = append(target, b...)

			case instRun:
				b, err := data.readByte()
				if err != nil {
					return err
				}
				start := len(target)
				target = target[:start+int(size)]
				fill := target[start:]
				for j := range fill {
					fill[j] = b
				}

			case instCopy:
				here := srcLen + uint64(len(target))
				addr, err := d.cache.decode(here, h.mode, addrs)
				if err != nil {
					return err
				}
				n := size
				if addr < srcLen {
					// Copy from the source segment. A copy may run past the end of the source
					// segment into the target window.
					fromSrc := n
					if rem := srcLen - addr; rem < fromSrc {
						fromSrc = rem
					}
					start := len(target)
					target = target[:start+int(fromSrc)]
					if err := readFullAt(d.source, target[start:], int64(w.srcPos+addr)); err != nil {
						return fmt.Errorf("failed to read source file: %w", err)
					}
					n -= fromSrc
					addr = srcLen
				}
				if n > 0 {
					// Copy from earlier in the target window. Source and destination may overlap,
					// in which case bytes written by this copy are read again (RFC 3284 section 3).
					from := int(addr - srcLen)
					if from+int(n) <= len(target) {
						target = append(target, target[from:from+int(n)]...)
					} else {
						for j := 0; j < int(n); j++ {
							target = append(target, target[from+j])
						}
					}
				}
			}
		}
	}

	if uint64(len(target)) != w.targetLen {
		return corruptf("decoded %d bytes but target window size is %d", len(target), w.targetLen)
	}
	for i := range secs {
		if r := secs[i].remaining(); r != 0 {
			return corruptf("%d unused bytes left in %s section", r, sectionNames[i])
		}
	}
	if w.indicator&vcdAdler32 != 0 {
		if sum := adler32.Checksum(target); sum != w.adler32 {
			return corruptf("Adler-32 checksum mismatch: expected %08x, got %08x", w.adler32, sum)
		}
	}
	d.target = target
	return nil
}

// section is a cursor over a fully loaded section.
type section struct {
	buf []byte
	pos int
}

func (s *section) remaining() int {
	return len(s.buf) - s.pos
}

func (s *section) readByte() (byte, error) {
	if s.pos >= len(s.buf) {
		return 0, corruptf("unexpected end of section")
	}
	b := s.buf[s.pos]
	s.pos++
	return b, nil
}

func (s *section) readVarint() (uint64, error) {
	var v uint64
	for i := 0; i < maxVarintLen; i++ {
		b, err := s.readByte()
		if err != nil {
			return 0, err
		}
		if v > (1<<64-1)>>7 {
			return 0, corruptf("integer overflow")
		}
		v = v<<7 | uint64(b&0x7f)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, corruptf("integer too long")
}

func (s *section) take(n uint64) ([]byte, error) {
	if n > uint64(s.remaining()) {
		return nil, corruptf("section too short: need %d bytes, have %d", n, s.remaining())
	}
	b := s.buf[s.pos : s.pos+int(n)]
	s.pos += int(n)
	return b, nil
}
