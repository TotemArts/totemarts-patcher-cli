package vcdiff

// Sizes of the address caches used by the default code table (RFC 3284 section 5.1).
const (
	nearCacheSize = 4
	sameCacheSize = 3
)

// Address modes (RFC 3284 section 5.3).
const (
	modeSelf  = 0
	modeHere  = 1
	modeFirst = 2 // First near mode, same modes follow the near modes.
)

// addressCache implements the near/same address caches used for decoding COPY addresses.
// It must be reset at the start of every window.
type addressCache struct {
	near     [nearCacheSize]uint64
	nextSlot int
	same     [sameCacheSize * 256]uint64
}

func (c *addressCache) reset() {
	*c = addressCache{}
}

func (c *addressCache) update(addr uint64) {
	c.near[c.nextSlot] = addr
	c.nextSlot = (c.nextSlot + 1) % nearCacheSize
	c.same[addr%uint64(len(c.same))] = addr
}

// decode decodes an address from the address section. here is the current location in the
// combined source segment + target window address space. The returned address is checked to
// be less than here.
func (c *addressCache) decode(here uint64, mode byte, addrs *section) (uint64, error) {
	var addr uint64
	switch {
	case mode == modeSelf:
		v, err := addrs.readVarint()
		if err != nil {
			return 0, err
		}
		addr = v
	case mode == modeHere:
		v, err := addrs.readVarint()
		if err != nil {
			return 0, err
		}
		if v > here {
			return 0, corruptf("HERE address offset %d is larger than current position %d", v, here)
		}
		addr = here - v
	case int(mode) < modeFirst+nearCacheSize:
		v, err := addrs.readVarint()
		if err != nil {
			return 0, err
		}
		addr = c.near[mode-modeFirst] + v
		if addr < v {
			return 0, corruptf("near address overflows")
		}
	case int(mode) < modeFirst+nearCacheSize+sameCacheSize:
		b, err := addrs.readByte()
		if err != nil {
			return 0, err
		}
		m := int(mode) - modeFirst - nearCacheSize
		addr = c.same[m*256+int(b)]
	default:
		return 0, corruptf("invalid address mode %d", mode)
	}
	if addr >= here {
		return 0, corruptf("copy address %d is not before current position %d", addr, here)
	}
	c.update(addr)
	return addr, nil
}
