package repo

import (
	"encoding/json"
	"sort"
	"sync"
)

// Location says where a blob is stored.
type Location struct {
	Pack   ID
	Offset uint32
	Length uint32
	Raw    uint32
}

// indexFile is the on-disk format of index/<id>.
type indexFile struct {
	Packs []indexPack `json:"packs"`
}

type indexPack struct {
	ID    ID           `json:"id"`
	Blobs []PackedBlob `json:"blobs"`
}

// slot is a Location in the index: the pack is a number into packIDs, not
// its 32-byte ID, so an entry takes 16 bytes of value instead of 44. A
// repository of a few million blobs keeps that map in memory for every
// backup, restore and check.
type slot struct {
	pack   uint32
	Offset uint32
	Length uint32
	Raw    uint32
}

// Index maps blobs to their location. It is safe for concurrent use.
type Index struct {
	mu      sync.RWMutex
	blobs   map[BlobHandle]slot
	packNo  map[ID]uint32 // every pack the index knows, with its number
	packIDs []ID          // number -> pack
	// recovered are packs that came from their own headers because an index
	// file was damaged. Their blobs can be read, but are not reused by new
	// backups (see Reusable) until RebuildIndex has verified the pack.
	recovered map[ID]struct{}
	// reissue are blobs whose indexed copy is known to be lost: a save of
	// one stores it again (it is not reusable), and the pack that then
	// receives it replaces the indexed location (repair from a copy).
	reissue map[BlobHandle]struct{}
	// trees are the folder lists (tree blobs) of each pack in pack order:
	// LoadTree reads neighbouring ones together (#155).
	trees map[ID][]PackedBlob
}

func newIndex() *Index {
	return &Index{blobs: map[BlobHandle]slot{}, packNo: map[ID]uint32{}, recovered: map[ID]struct{}{}, reissue: map[BlobHandle]struct{}{}, trees: map[ID][]PackedBlob{}}
}

// replaceWith gives x the contents of n, which is not used any more. The
// readers of x see either the old contents or the new ones.
func (x *Index) replaceWith(n *Index) {
	x.mu.Lock()
	defer x.mu.Unlock()
	// reissue stays: what a repair marked as lost is still lost.
	x.blobs, x.packNo, x.packIDs, x.recovered, x.trees = n.blobs, n.packNo, n.packIDs, n.recovered, n.trees
}

// packTrees returns the tree blobs stored in pack, in pack order. The
// slice is shared: callers must not change it.
func (x *Index) packTrees(pack ID) []PackedBlob {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.trees[pack]
}

// addRecoveredPack is addPack for a pack read from its header.
func (x *Index) addRecoveredPack(pack ID, blobs []PackedBlob) {
	x.mu.Lock()
	x.recovered[pack] = struct{}{}
	x.mu.Unlock()
	x.addPack(pack, blobs)
}

// RecoveredPacks returns the packs that were read from their headers and are
// not verified yet.
func (x *Index) RecoveredPacks() []ID {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make([]ID, 0, len(x.recovered))
	for p := range x.recovered {
		out = append(out, p)
	}
	return out
}

// Reusable reports whether a blob is indexed in a pack that a new backup may
// deduplicate against: not in a pack taken from its header only. A pack
// that repair dropped as damaged can come back that way (its header is
// intact, its data is not), and reusing it would keep the lost data.
func (x *Index) Reusable(h BlobHandle) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if _, ok := x.reissue[h]; ok {
		return false
	}
	l, ok := x.blobs[h]
	if !ok {
		return false
	}
	_, rec := x.recovered[x.packIDs[l.pack]]
	return !rec
}

func (x *Index) addPack(pack ID, blobs []PackedBlob) {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, known := x.packNo[pack]
	if !known {
		var trees []PackedBlob
		for _, b := range blobs {
			if b.Type == TreeBlob {
				trees = append(trees, b)
			}
		}
		if len(trees) > 0 {
			sort.Slice(trees, func(i, j int) bool { return trees[i].Offset < trees[j].Offset })
			x.trees[pack] = trees
		}
	}
	no := x.numberOf(pack)
	_, newRec := x.recovered[pack]
	for _, b := range blobs {
		h := BlobHandle{Type: b.Type, ID: b.ID}
		if _, ok := x.reissue[h]; ok && !newRec {
			x.blobs[h] = slot{pack: no, Offset: b.Offset, Length: b.Length, Raw: b.Raw}
			delete(x.reissue, h)
			continue
		}
		if old, ok := x.blobs[h]; ok {
			// Duplicate copy in another pack; first one wins, except that a
			// copy in a recovered (unverified) pack gives way to a copy in
			// a pack the index lists: a backup that stored the data again.
			_, oldRec := x.recovered[x.packIDs[old.pack]]
			if !oldRec || newRec {
				continue
			}
		}
		x.blobs[h] = slot{pack: no, Offset: b.Offset, Length: b.Length, Raw: b.Raw}
	}
}

// numberOf returns the number of a pack, giving it the next one when the
// index does not know it yet (x.mu held).
func (x *Index) numberOf(pack ID) uint32 {
	if no, ok := x.packNo[pack]; ok {
		return no
	}
	no := uint32(len(x.packIDs)) // #nosec G115 -- a repository does not hold four billion packs
	x.packIDs = append(x.packIDs, pack)
	x.packNo[pack] = no
	return no
}

// location turns a slot into the Location callers see (x.mu held).
func (x *Index) location(l slot) Location {
	return Location{Pack: x.packIDs[l.pack], Offset: l.Offset, Length: l.Length, Raw: l.Raw}
}

// Lookup returns the location of a blob.
func (x *Index) Lookup(h BlobHandle) (Location, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	l, ok := x.blobs[h]
	if !ok {
		return Location{}, false
	}
	return x.location(l), true
}

// Has reports whether a blob is indexed.
func (x *Index) Has(h BlobHandle) bool {
	_, ok := x.Lookup(h)
	return ok
}

// Len returns the number of indexed blobs.
func (x *Index) Len() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.blobs)
}

// StoredBytes is the size of the indexed data as stored (compressed and
// encrypted), i.e. roughly the space the repository takes on the storage.
func (x *Index) StoredBytes() uint64 {
	x.mu.RLock()
	defer x.mu.RUnlock()
	var n uint64
	for _, l := range x.blobs {
		n += uint64(l.Length)
	}
	return n
}

// Packs returns the set of packs referenced by the index.
func (x *Index) Packs() map[ID]struct{} {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make(map[ID]struct{}, len(x.packNo))
	for k := range x.packNo {
		out[k] = struct{}{}
	}
	return out
}

func encodeIndexFile(packs []indexPack) ([]byte, error) {
	return json.Marshal(indexFile{Packs: packs})
}

func decodeIndexFile(b []byte) (indexFile, error) {
	if f, ok := decodeIndexFast(b); ok {
		return f, nil
	}
	var f indexFile
	err := json.Unmarshal(b, &f)
	return f, err
}

// markReissue makes the blobs not reusable until a pack stores them again.
func (x *Index) markReissue(hs []BlobHandle) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.reissue == nil {
		x.reissue = map[BlobHandle]struct{}{}
	}
	for _, h := range hs {
		x.reissue[h] = struct{}{}
	}
}

// clearReissue forgets blobs that were not stored again.
func (x *Index) clearReissue() {
	x.mu.Lock()
	x.reissue = nil
	x.mu.Unlock()
}
