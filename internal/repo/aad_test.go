package repo

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// FMT-01: a repository written now says format version 2 and every sealed
// object carries the v2 envelope. FMT-03: a v2 blob or file passed off as
// another type or under another name fails authentication.
func TestFormatV2ObjectsBindTypeAndName(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 64<<10, Password("pw"))
	if FormatVersion != 2 || r.cfg.Version != 2 {
		t.Fatalf("format version: const %d, config %d", FormatVersion, r.cfg.Version)
	}
	data := []byte(strings.Repeat("some data to seal ", 200))
	id, added, err := r.SaveBlob(ctx, DataBlob, data)
	if err != nil || !added {
		t.Fatalf("save blob: %v %v", added, err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	loc, ok := r.idx.Lookup(BlobHandle{Type: DataBlob, ID: id})
	if !ok {
		t.Fatal("blob not indexed")
	}
	stored, err := r.be.LoadRange(ctx, packName(loc.Pack), int64(loc.Offset), int(loc.Length))
	if err != nil {
		t.Fatal(err)
	}
	if !isV2(stored) {
		t.Fatal("new blob has no v2 envelope")
	}
	// The pack is named by the hash of its content before the header, which
	// the v2 header binds as associated data (its name).
	pack, err := be.Load(ctx, packName(loc.Pack))
	if err != nil {
		t.Fatal(err)
	}
	hl := int(binary.LittleEndian.Uint32(pack[len(pack)-packTrailerLen:]))
	hdrStart := len(pack) - packTrailerLen - hl
	if Hash(pack[:hdrStart]) != loc.Pack {
		t.Error("a v2 pack is not named by the hash of its content before the header")
	}
	if !isV2(pack[hdrStart : len(pack)-packTrailerLen]) {
		t.Error("the pack header has no v2 envelope")
	}
	if _, err := r.ReadPackHeader(ctx, loc.Pack); err != nil {
		t.Errorf("ReadPackHeader: %v", err)
	}
	if _, _, err := r.openObject("pack-header", Hash([]byte("other pack")).String(), pack[hdrStart:len(pack)-packTrailerLen]); err == nil {
		t.Error("a pack header opened under another name")
	}
	// The key file's sealed master key is v2 as well (rule: kind key, no name).
	for n, b := range be.objects("keys/") {
		var kf keyFile
		if err := json.Unmarshal(b, &kf); err != nil {
			t.Fatal(err)
		}
		if !isV2(kf.Data) {
			t.Errorf("key file %s: no v2 envelope", n)
		}
	}
	// Snapshot and index files are v2 and named by the hash of their plain text.
	sn := saveTestSnapshot(t, r)
	snName := "snapshots/" + sn.ID.String()
	snRaw := be.objs[snName]
	if !isV2(snRaw) {
		t.Fatal("new snapshot has no v2 envelope")
	}
	var idxName string
	for n := range be.objects("index/") {
		idxName = n
	}
	idxRaw := be.objs[idxName]
	if !isV2(idxRaw) {
		t.Fatal("new index file has no v2 envelope")
	}
	base := idxName[strings.LastIndex(idxName, "/")+1:]
	plain, _, err := r.openObject("index", base, idxRaw)
	if err != nil || Hash(plain).String() != base {
		t.Fatalf("v2 index is not named by the hash of its plain text: %v", err)
	}

	// FMT-03: the same bytes under another blob type or ID, another
	// snapshot name, another index name or the wrong folder all fail.
	if _, err := r.decodeBlob(id, TreeBlob, stored, loc.Raw); err == nil || !strings.Contains(err.Error(), "decryption failed") {
		t.Errorf("a blob was accepted as another blob type: %v", err)
	}
	if _, err := r.decodeBlob(Hash([]byte("another blob")), DataBlob, stored, loc.Raw); err == nil || !strings.Contains(err.Error(), "decryption failed") {
		t.Errorf("a blob was accepted under another ID: %v", err)
	}
	otherSn := "snapshots/" + strings.Repeat("0", 64)
	be.objs[otherSn] = snRaw
	if _, err := r.loadSnapshotFile(ctx, otherSn); err == nil || !strings.Contains(err.Error(), "decryption failed") {
		t.Errorf("a snapshot file was accepted under another name: %v", err)
	}
	otherIdx := "index/" + strings.Repeat("1", 64)
	if _, err := r.parseIndexFile(otherIdx, idxRaw); err == nil || !strings.Contains(err.Error(), "decryption failed") {
		t.Errorf("an index file was accepted under another name: %v", err)
	}
	snAsIdx := "snapshots/" + strings.Repeat("2", 64)
	be.objs[snAsIdx] = idxRaw
	if _, err := r.loadSnapshotFile(ctx, snAsIdx); err == nil || !strings.Contains(err.Error(), "decryption failed") {
		t.Errorf("an index file was accepted as a snapshot: %v", err)
	}
}

// An unencrypted repository has nothing to bind: it keeps storing plain
// objects (names unchanged) and still says format version 2.
func TestFormatV2UnencryptedKeepsPlainStore(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 64<<10)
	if r.cfg.Version != 2 {
		t.Fatalf("config version %d", r.cfg.Version)
	}
	data := []byte("plain data")
	id, _, err := r.SaveBlob(ctx, DataBlob, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := r.LoadBlob(ctx, DataBlob, id); err != nil || string(got) != string(data) {
		t.Fatalf("load blob: %q %v", got, err)
	}
	for n, b := range be.objs {
		if strings.HasPrefix(n, "index/") && isV2(b) {
			t.Errorf("unencrypted index file %s carries a v2 envelope", n)
		}
	}
}

// immutableMemBackend refuses different bytes under a name that exists,
// as a hardened repository (or Object Lock storage) does.
type immutableMemBackend struct{ *memBackend }

func (b *immutableMemBackend) Save(ctx context.Context, name string, data []byte) error {
	if old, ok := b.objs[name]; ok && !bytes.Equal(old, data) {
		return errors.New("save " + name + ": file already exists with different content")
	}
	b.objs[name] = data
	return nil
}

// Saving the same snapshot, index content or recover note again must not fail
// on an immutable storage: a format 2 name is the hash of the plain text, so
// a second save would be different bytes (a fresh nonce) under that name.
func TestFormatV2SavingSameContentAgainIsIdempotent(t *testing.T) {
	ctx := context.Background()
	be := &immutableMemBackend{memBackend: newMemBackend()}
	r := newTestRepo(t, be, 64<<10, Password("pw"))
	sn := saveTestSnapshot(t, r)
	name := "snapshots/" + sn.ID.String()
	first := be.objs[name]
	if _, err := r.SaveSnapshot(ctx, sn); err != nil {
		t.Fatalf("saving the same snapshot again: %v", err)
	}
	if !bytes.Equal(first, be.objs[name]) {
		t.Error("the snapshot was sealed again instead of keeping the stored object")
	}
	// An index rebuild writes the same index content again.
	for n, raw := range be.objects("index/") {
		f, err := r.parseIndexFile(n, raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.saveIndexFile(ctx, f.Packs)
		if err != nil {
			t.Fatalf("saving the same index content again: %v", err)
		}
		if got != n {
			t.Errorf("index name %s, want %s", got, n)
		}
	}
	// A recover note saved twice (its Written time is kept on the first save).
	note := &RecoverNote{Run: 1, Hostname: "pc1", Started: time.Now().UTC().Truncate(time.Second), Paths: []string{"/data"}}
	n1, err := r.saveRecoverNote(ctx, note)
	if err != nil {
		t.Fatal(err)
	}
	nraw := be.objs[n1]
	if n2, err := r.saveRecoverNote(ctx, note); err != nil || n2 != n1 {
		t.Fatalf("saving the same recover note again: %s %v", n2, err)
	}
	if !bytes.Equal(nraw, be.objs[n1]) {
		t.Error("the recover note was sealed again instead of keeping the stored object")
	}
}
