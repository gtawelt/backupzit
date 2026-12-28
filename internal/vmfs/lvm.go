package vmfs

import (
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// lvmLabel returns the offset of the LVM2 label in the first sectors, or -1.
func lvmLabel(b []byte) int {
	for s := 0; s < 4; s++ {
		off := s * 512
		if len(b) >= off+32 && string(b[off:off+8]) == "LABELONE" && string(b[off+24:off+32]) == "LVM2 001" {
			return off
		}
	}
	return -1
}

// lvmPV is an LVM physical volume with the volume group metadata it holds.
type lvmPV struct {
	r      io.ReaderAt
	uuid   string // without dashes
	vgName string
	vg     map[string]any
	seqno  int64
}

// vgID is the volume group's UUID; PVs of one group share it.
func (p *lvmPV) vgID() string { return fmt.Sprint(p.vg["id"]) }

// readPV reads the label and the volume group metadata of a physical volume.
func readPV(r io.ReaderAt) (*lvmPV, error) {
	b := make([]byte, 4096)
	if _, err := r.ReadAt(b, 0); err != nil && err != io.EOF {
		return nil, err
	}
	lo := lvmLabel(b)
	if lo < 0 {
		return nil, fmt.Errorf("no LVM label")
	}
	ph := lo + int(binary.LittleEndian.Uint32(b[lo+20:]))
	if ph < 0 || ph+32+8+32 > len(b) {
		return nil, fmt.Errorf("damaged LVM label")
	}
	pv := &lvmPV{r: r, uuid: string(b[ph : ph+32])}
	p := ph + 32 + 8
	// Data areas, then metadata areas, each list ends with a zero entry.
	for p+16 <= len(b) && binary.LittleEndian.Uint64(b[p:]) != 0 {
		p += 16
	}
	p += 16
	var text string
	for ; p+16 <= len(b) && binary.LittleEndian.Uint64(b[p:]) != 0; p += 16 {
		mdaOff := int64(binary.LittleEndian.Uint64(b[p:])) // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
		t, err := readMetadata(r, mdaOff)
		if err == nil {
			text = t
			break
		}
	}
	if text == "" {
		return nil, fmt.Errorf("no LVM metadata")
	}
	cfg, err := parseLVMConfig(text)
	if err != nil {
		return nil, err
	}
	for k, v := range cfg {
		if m, ok := v.(map[string]any); ok {
			if _, ok := m["physical_volumes"]; ok {
				pv.vgName, pv.vg = k, m
			}
		}
	}
	if pv.vg == nil {
		return nil, fmt.Errorf("no volume group in the metadata")
	}
	pv.seqno = toInt(pv.vg["seqno"])
	return pv, nil
}

// lvmVolumes returns the logical volumes of the volume groups that have a
// physical volume in local. Their other physical volumes are looked up in
// all (which holds local too): other partitions of the same disk or other
// disks of the machine. A logical volume that cannot be read is listed
// with the reason and no reader, so it shows but cannot be opened.
func lvmVolumes(local, all []*lvmPV) []Volume {
	var out []Volume
	seen := map[string]bool{}
	for _, pv := range local {
		id := pv.vgID()
		if seen[id] {
			continue
		}
		seen[id] = true
		// The copy with the highest sequence number is the current one.
		var group []*lvmPV
		cur := pv
		for _, o := range all {
			if o.vgID() == id {
				group = append(group, o)
				if o.seqno > cur.seqno {
					cur = o
				}
			}
		}
		out = append(out, newVG(cur, group).volumes(maxVolumes-len(out))...)
	}
	return out
}

// lvmVG resolves logical volumes of one volume group.
type lvmVG struct {
	name   string
	extent int64
	pvs    map[string]pvArea // by metadata name (pv0, pv1, ...)
	lvs    map[string]any
}

type pvArea struct {
	r       io.ReaderAt // nil: not found in the backup
	peStart int64
	device  string // as LVM last saw it, for messages
}

func newVG(meta *lvmPV, group []*lvmPV) *lvmVG {
	g := &lvmVG{name: meta.vgName, extent: toInt(meta.vg["extent_size"]) * 512, pvs: map[string]pvArea{}}
	g.lvs, _ = meta.vg["logical_volumes"].(map[string]any)
	pvs, _ := meta.vg["physical_volumes"].(map[string]any)
	for name, v := range pvs {
		m, _ := v.(map[string]any)
		a := pvArea{peStart: toInt(m["pe_start"]) * 512, device: fmt.Sprint(m["device"])}
		id := strings.ReplaceAll(fmt.Sprint(m["id"]), "-", "")
		for _, p := range group {
			if p.uuid == id {
				a.r = p.r
			}
		}
		g.pvs[name] = a
	}
	return g
}

// volumes lists the visible logical volumes (not the hidden parts of
// mirrors, RAID or thin pools), at most limit.
func (g *lvmVG) volumes(limit int) []Volume {
	var names []string
	for n, v := range g.lvs {
		lv, _ := v.(map[string]any)
		if st, _ := lv["status"].([]any); slices.Contains(st, any("VISIBLE")) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	names = names[:min(len(names), limit)]
	var out []Volume
	for _, n := range names {
		v := Volume{ID: "lvm/" + g.name + "/" + n, Name: "LVM " + g.name + "/" + n}
		r, size, err := g.reader(n, 0)
		v.Size = size
		if err != nil {
			v.Name += " (" + err.Error() + ")"
			out = append(out, v)
			continue
		}
		v.r = r
		detect(&v)
		out = append(out, v)
	}
	return out
}

// maxLVDepth bounds logical volumes made of other logical volumes (a
// mirror leg is one level; crafted metadata could loop).
const maxLVDepth = 4

// maxSegments bounds the segments and stripes taken from metadata.
const maxSegments = 100000

// reader maps logical volume name onto the physical volumes.
func (g *lvmVG) reader(name string, depth int) (io.ReaderAt, int64, error) {
	if depth > maxLVDepth {
		return nil, 0, fmt.Errorf("logical volumes nested too deep")
	}
	lv, ok := g.lvs[name].(map[string]any)
	if !ok {
		return nil, 0, fmt.Errorf("logical volume %s missing in the metadata", name)
	}
	if g.extent <= 0 {
		return nil, 0, fmt.Errorf("invalid extent size")
	}
	n := toInt(lv["segment_count"])
	if n <= 0 || n > maxSegments {
		return nil, 0, fmt.Errorf("invalid segment count")
	}
	l := &lvReader{}
	var failed error
	for i := int64(1); i <= n; i++ {
		s, _ := lv["segment"+strconv.FormatInt(i, 10)].(map[string]any)
		seg := segment{start: toInt(s["start_extent"]) * g.extent, length: toInt(s["extent_count"]) * g.extent}
		if seg.start < 0 || seg.length <= 0 {
			return nil, 0, fmt.Errorf("invalid segment")
		}
		l.size = max(l.size, seg.start+seg.length)
		if failed != nil {
			continue // keep counting the size
		}
		failed = g.areas(&seg, s, depth)
		l.segs = append(l.segs, seg)
	}
	if failed != nil {
		return nil, l.size, failed
	}
	sort.Slice(l.segs, func(i, j int) bool { return l.segs[i].start < l.segs[j].start })
	return l, l.size, nil
}

// areas fills in where the data of segment seg (metadata s) is.
func (g *lvmVG) areas(seg *segment, s map[string]any, depth int) error {
	typ := fmt.Sprint(s["type"])
	switch typ {
	case "striped", "linear":
		list, _ := s["stripes"].([]any)
		count := toInt(s["stripe_count"])
		if count < 1 || count > 128 || int64(len(list)) != 2*count {
			return fmt.Errorf("invalid stripes")
		}
		if count > 1 {
			seg.stripe = toInt(s["stripe_size"]) * 512
			if seg.stripe <= 0 {
				return fmt.Errorf("invalid stripe size")
			}
		}
		for k := 0; k < len(list); k += 2 {
			a, err := g.area(fmt.Sprint(list[k]), toInt(list[k+1]), depth)
			if err != nil {
				return err
			}
			seg.areas = append(seg.areas, a)
		}
		return nil
	case "mirror":
		// Every leg holds all data; the first one is read.
		list, _ := s["mirrors"].([]any)
		if len(list) < 2 {
			return fmt.Errorf("invalid mirror")
		}
		a, err := g.area(fmt.Sprint(list[0]), toInt(list[1]), depth)
		if err != nil {
			return err
		}
		seg.areas = []area{a}
		return nil
	case "raid1":
		// raids = [meta0, image0, meta1, image1, ...]; every image holds
		// all data from its start.
		list, _ := s["raids"].([]any)
		if len(list) < 2 {
			return fmt.Errorf("invalid RAID 1")
		}
		r, _, err := g.reader(fmt.Sprint(list[1]), depth+1)
		if err != nil {
			return err
		}
		seg.areas = []area{{r: r}}
		return nil
	case "zero":
		seg.areas = []area{{r: zeros{}}}
		return nil
	case "thin", "thin-pool":
		return fmt.Errorf("thin provisioned: not supported yet")
	}
	return fmt.Errorf("%s volume: not supported yet", typ)
}

// area resolves an area of a segment: name is a physical volume (pv0) or,
// in mirrors, a hidden logical volume; ext is the first extent there.
func (g *lvmVG) area(name string, ext int64, depth int) (area, error) {
	if ext < 0 {
		return area{}, fmt.Errorf("invalid extent")
	}
	if pv, ok := g.pvs[name]; ok {
		if pv.r == nil {
			return area{}, fmt.Errorf("physical volume %s (%s) is not in this backup", name, pv.device)
		}
		return area{r: pv.r, off: pv.peStart + ext*g.extent}, nil
	}
	r, _, err := g.reader(name, depth+1)
	if err != nil {
		return area{}, err
	}
	return area{r: r, off: ext * g.extent}, nil
}

func readMetadata(r io.ReaderAt, mdaOff int64) (string, error) {
	h := make([]byte, 512)
	if _, err := r.ReadAt(h, mdaOff); err != nil {
		return "", err
	}
	if string(h[4:20]) != " LVM2 x[5A%r0N*>" {
		return "", fmt.Errorf("bad metadata header")
	}
	size := int64(binary.LittleEndian.Uint64(h[32:])) // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
	off := int64(binary.LittleEndian.Uint64(h[40:]))  // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
	n := int64(binary.LittleEndian.Uint64(h[48:]))    // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
	if n <= 0 || n > 4<<20 {                          // the default area has 1 MiB
		return "", fmt.Errorf("no metadata")
	}
	buf := make([]byte, n)
	first := min(n, size-off) // circular buffer
	if _, err := r.ReadAt(buf[:first], mdaOff+off); err != nil {
		return "", err
	}
	if first < n {
		// The ring buffer continues after the 512 byte header.
		if _, err := r.ReadAt(buf[first:], mdaOff+512); err != nil {
			return "", err
		}
	}
	return strings.TrimRight(string(buf), "\x00"), nil
}

// segment maps extents of a logical volume: [start, start+length) of the
// volume is in areas, striped in units of stripe bytes when there are
// several.
type segment struct {
	start, length int64
	areas         []area
	stripe        int64
}

type area struct {
	r   io.ReaderAt
	off int64
}

// locate returns where offset rel of the segment is and how many bytes
// follow there contiguously.
func (s *segment) locate(rel int64) (area, int64) {
	if len(s.areas) == 1 {
		a := s.areas[0]
		return area{r: a.r, off: a.off + rel}, s.length - rel
	}
	n := int64(len(s.areas))
	chunk, in := rel/s.stripe, rel%s.stripe
	a := s.areas[chunk%n]
	return area{r: a.r, off: a.off + chunk/n*s.stripe + in}, s.stripe - in
}

type lvReader struct {
	segs []segment // sorted by start
	size int64
}

func (l *lvReader) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	for n < len(b) {
		pos := off + int64(n)
		if pos >= l.size {
			return n, io.EOF
		}
		i := sort.Search(len(l.segs), func(i int) bool { return l.segs[i].start+l.segs[i].length > pos })
		if i == len(l.segs) || pos < l.segs[i].start {
			return n, fmt.Errorf("offset %d outside the logical volume", pos)
		}
		a, avail := l.segs[i].locate(pos - l.segs[i].start)
		chunk := min(int64(len(b)-n), avail)
		k, err := a.r.ReadAt(b[n:n+int(chunk)], a.off)
		n += k
		if err != nil && !(err == io.EOF && k == int(chunk)) {
			return n, err
		}
	}
	return n, nil
}

type zeros struct{}

func (zeros) ReadAt(b []byte, _ int64) (int, error) {
	clear(b)
	return len(b), nil
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// parseLVMConfig parses the LVM text metadata format into nested maps:
// sections {..}, key = value, arrays [..], strings and integers.
func parseLVMConfig(s string) (map[string]any, error) {
	p := &lvmParser{s: s}
	return p.section(false)
}

type lvmParser struct {
	s     string
	pos   int
	depth int
}

// maxLVMDepth bounds the nesting of LVM metadata sections and arrays (real
// metadata nests about four levels); deeper input is crafted or damaged.
const maxLVMDepth = 32

func (p *lvmParser) skip() {
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '#':
			for p.pos < len(p.s) && p.s[p.pos] != '\n' {
				p.pos++
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *lvmParser) ident() string {
	start := p.pos
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '=' || c == '{' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '}' {
			break
		}
		p.pos++
	}
	return p.s[start:p.pos]
}

func (p *lvmParser) section(nested bool) (map[string]any, error) {
	if p.depth++; p.depth > maxLVMDepth {
		return nil, fmt.Errorf("LVM metadata nested too deep")
	}
	defer func() { p.depth-- }()
	m := map[string]any{}
	for {
		p.skip()
		if p.pos >= len(p.s) {
			if nested {
				return nil, fmt.Errorf("unexpected end of LVM metadata")
			}
			return m, nil
		}
		if p.s[p.pos] == '}' {
			p.pos++
			return m, nil
		}
		key := p.ident()
		if key == "" {
			return nil, fmt.Errorf("syntax error in LVM metadata at %d", p.pos)
		}
		p.skip()
		if p.pos >= len(p.s) {
			return nil, fmt.Errorf("unexpected end of LVM metadata")
		}
		switch p.s[p.pos] {
		case '{':
			p.pos++
			sub, err := p.section(true)
			if err != nil {
				return nil, err
			}
			m[key] = sub
		case '=':
			p.pos++
			p.skip()
			v, err := p.value()
			if err != nil {
				return nil, err
			}
			m[key] = v
		default:
			return nil, fmt.Errorf("syntax error in LVM metadata at %d", p.pos)
		}
	}
}

func (p *lvmParser) value() (any, error) {
	if p.pos >= len(p.s) {
		return nil, fmt.Errorf("unexpected end of LVM metadata")
	}
	switch c := p.s[p.pos]; {
	case c == '"':
		p.pos++
		var b strings.Builder
		for p.pos < len(p.s) && p.s[p.pos] != '"' {
			if p.s[p.pos] == '\\' && p.pos+1 < len(p.s) {
				p.pos++
			}
			b.WriteByte(p.s[p.pos])
			p.pos++
		}
		p.pos++
		return b.String(), nil
	case c == '[':
		// Arrays nest through value() itself, so they count against the
		// same depth as sections: "a = [[[[..." would otherwise recurse once
		// per byte and overflow the stack, which recover() cannot catch.
		if p.depth++; p.depth > maxLVMDepth {
			return nil, fmt.Errorf("LVM metadata nested too deep")
		}
		defer func() { p.depth-- }()
		p.pos++
		var arr []any
		for {
			p.skip()
			if p.pos >= len(p.s) {
				return nil, fmt.Errorf("unexpected end of LVM metadata")
			}
			if p.s[p.pos] == ']' {
				p.pos++
				return arr, nil
			}
			if p.s[p.pos] == ',' {
				p.pos++
				continue
			}
			v, err := p.value()
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
	default:
		start := p.pos
		for p.pos < len(p.s) && (p.s[p.pos] == '-' || p.s[p.pos] == '.' || (p.s[p.pos] >= '0' && p.s[p.pos] <= '9')) {
			p.pos++
		}
		if start == p.pos {
			return nil, fmt.Errorf("syntax error in LVM metadata at %d", p.pos)
		}
		n, err := strconv.ParseInt(p.s[start:p.pos], 10, 64)
		if err != nil {
			return p.s[start:p.pos], nil
		}
		return n, nil
	}
}
