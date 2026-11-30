package vcdiff

// Instruction types as defined in RFC 3284 section 5.4.
const (
	instNoop byte = iota
	instAdd
	instRun
	instCopy
)

// A half instruction: one of the (up to) two instructions an opcode decodes to.
type halfInst struct {
	typ  byte
	size byte // 0 means the size follows in the instruction section.
	mode byte // Only meaningful for copies.
}

// An entry in the code table, indexed by opcode.
type codeEntry [2]halfInst

// defaultCodeTable is the code table from RFC 3284 section 5.6. xdelta3 never emits custom code
// tables so this is the only one supported.
var defaultCodeTable = buildDefaultCodeTable()

func buildDefaultCodeTable() (table [256]codeEntry) {
	idx := 0
	add := func(e codeEntry) {
		table[idx] = e
		idx++
	}

	// [0]: RUN, size follows.
	add(codeEntry{{typ: instRun}})
	// [1,18]: ADD with size 0 (follows) and 1-17.
	for size := 0; size <= 17; size++ {
		add(codeEntry{{typ: instAdd, size: byte(size)}})
	}
	// [19,162]: COPY with size 0 (follows) and 4-18 for each of the 9 modes.
	for mode := 0; mode <= 8; mode++ {
		add(codeEntry{{typ: instCopy, mode: byte(mode)}})
		for size := 4; size <= 18; size++ {
			add(codeEntry{{typ: instCopy, size: byte(size), mode: byte(mode)}})
		}
	}
	// [163,234]: ADD size 1-4 followed by COPY size 4-6 for modes 0-5.
	for mode := 0; mode <= 5; mode++ {
		for addSize := 1; addSize <= 4; addSize++ {
			for copySize := 4; copySize <= 6; copySize++ {
				add(codeEntry{
					{typ: instAdd, size: byte(addSize)},
					{typ: instCopy, size: byte(copySize), mode: byte(mode)},
				})
			}
		}
	}
	// [235,246]: ADD size 1-4 followed by COPY size 4 for modes 6-8.
	for mode := 6; mode <= 8; mode++ {
		for addSize := 1; addSize <= 4; addSize++ {
			add(codeEntry{
				{typ: instAdd, size: byte(addSize)},
				{typ: instCopy, size: 4, mode: byte(mode)},
			})
		}
	}
	// [247,255]: COPY size 4 for modes 0-8 followed by ADD size 1.
	for mode := 0; mode <= 8; mode++ {
		add(codeEntry{
			{typ: instCopy, size: 4, mode: byte(mode)},
			{typ: instAdd, size: 1},
		})
	}

	if idx != 256 {
		panic("vcdiff: default code table has wrong number of entries")
	}
	return table
}
