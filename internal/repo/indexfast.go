package repo

// A decoder for the index files this program writes. encoding/json took
// about 1.2 µs per blob, which is seconds for the index of a large
// repository on every backup, restore and check. The fast path reads exactly
// what encodeIndexFile writes (known keys in lower case, plain numbers and
// hex IDs, no escapes); anything else, such as another key order or an
// unknown key, makes it give up so that encoding/json decides, with its
// usual results and errors.

type fastIndex struct {
	b []byte
	i int
}

func (p *fastIndex) ws() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

// lit consumes s after optional white space.
func (p *fastIndex) lit(s string) bool {
	p.ws()
	if len(p.b)-p.i < len(s) || string(p.b[p.i:p.i+len(s)]) != s {
		return false
	}
	p.i += len(s)
	return true
}

func (p *fastIndex) peek() byte {
	p.ws()
	if p.i >= len(p.b) {
		return 0
	}
	return p.b[p.i]
}

func hexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// id reads a quoted 64 character hex string.
func (p *fastIndex) id(out *ID) bool {
	p.ws()
	if len(p.b)-p.i < 66 || p.b[p.i] != '"' || p.b[p.i+65] != '"' {
		return false
	}
	h := p.b[p.i+1 : p.i+65]
	for k := 0; k < 32; k++ {
		hi, ok1 := hexNibble(h[2*k])
		lo, ok2 := hexNibble(h[2*k+1])
		if !ok1 || !ok2 {
			return false
		}
		out[k] = hi<<4 | lo
	}
	p.i += 66
	return true
}

// u32 reads a number of at most 32 bits without sign, fraction or exponent.
func (p *fastIndex) u32() (uint32, bool) {
	p.ws()
	start := p.i
	var v uint64
	for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
		v = v*10 + uint64(p.b[p.i]-'0')
		if v > 1<<32-1 {
			return 0, false
		}
		p.i++
	}
	n := p.i - start
	if n == 0 || (n > 1 && p.b[start] == '0') {
		return 0, false
	}
	if p.i < len(p.b) {
		switch p.b[p.i] {
		case '.', 'e', 'E':
			return 0, false
		}
	}
	return uint32(v), true
}

// blob reads {"t":1,"id":"…","o":0,"l":0[,"u":0]}.
func (p *fastIndex) blob(bl *PackedBlob) bool {
	if !p.lit(`{"t":`) {
		return false
	}
	t, ok := p.u32()
	if !ok || t > 255 || !p.lit(`,"id":`) || !p.id(&bl.ID) || !p.lit(`,"o":`) {
		return false
	}
	bl.Type = BlobType(t)
	if bl.Offset, ok = p.u32(); !ok || !p.lit(`,"l":`) {
		return false
	}
	if bl.Length, ok = p.u32(); !ok {
		return false
	}
	if p.peek() == ',' {
		if !p.lit(`,"u":`) {
			return false
		}
		if bl.Raw, ok = p.u32(); !ok {
			return false
		}
	}
	return p.lit("}")
}

func (p *fastIndex) pack(ip *indexPack) bool {
	if !p.lit(`{"id":`) || !p.id(&ip.ID) || !p.lit(`,"blobs":`) {
		return false
	}
	if p.lit("null") { // a pack without blobs is written so
		return p.lit("}")
	}
	if !p.lit("[") {
		return false
	}
	// A blob takes about 100 bytes of text: size the slice by the rest of
	// the file at most, so that growing it does not copy again and again.
	ip.Blobs = make([]PackedBlob, 0, 16)
	if p.peek() == ']' {
		p.i++
		return p.lit("}")
	}
	for {
		ip.Blobs = append(ip.Blobs, PackedBlob{})
		if !p.blob(&ip.Blobs[len(ip.Blobs)-1]) {
			return false
		}
		switch p.peek() {
		case ',':
			p.i++
		case ']':
			p.i++
			return p.lit("}")
		default:
			return false
		}
	}
}

// decodeIndexFast returns false when b is not in the form encodeIndexFile
// writes.
func decodeIndexFast(b []byte) (indexFile, bool) {
	p := &fastIndex{b: b}
	var f indexFile
	if !p.lit(`{"packs":[`) {
		return f, false
	}
	f.Packs = []indexPack{}
	if p.peek() == ']' {
		p.i++
	} else {
		for {
			f.Packs = append(f.Packs, indexPack{})
			if !p.pack(&f.Packs[len(f.Packs)-1]) {
				return indexFile{}, false
			}
			c := p.peek()
			p.i++
			if c == ']' {
				break
			}
			if c != ',' {
				return indexFile{}, false
			}
		}
	}
	if !p.lit("}") {
		return indexFile{}, false
	}
	p.ws()
	if p.i != len(p.b) {
		return indexFile{}, false
	}
	return f, true
}
