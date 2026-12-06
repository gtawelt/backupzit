package repo

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDecodeIndexFastMatchesJSON(t *testing.T) {
	packs := benchPacks(5, 40)
	packs[1].Blobs[3].Raw = 0
	packs[2].Blobs = nil
	packs[3].Blobs[0].Type = TreeBlob
	packs[3].Blobs[1].Offset, packs[3].Blobs[1].Length, packs[3].Blobs[1].Raw = 1<<32-1, 1<<32-1, 1<<32-1
	raw, err := encodeIndexFile(packs)
	if err != nil {
		t.Fatal(err)
	}
	fast, ok := decodeIndexFast(raw)
	if !ok {
		t.Fatal("the fast path refused what encodeIndexFile wrote")
	}
	var want indexFile
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(fast.Packs) != len(want.Packs) {
		t.Fatalf("%d packs, want %d", len(fast.Packs), len(want.Packs))
	}
	for i := range want.Packs {
		if fast.Packs[i].ID != want.Packs[i].ID || len(fast.Packs[i].Blobs) != len(want.Packs[i].Blobs) ||
			(len(want.Packs[i].Blobs) > 0 && !reflect.DeepEqual(fast.Packs[i].Blobs, want.Packs[i].Blobs)) {
			t.Fatalf("pack %d differs", i)
		}
	}
	if _, err := decodeIndexFile([]byte(" \n" + string(raw) + "\n")); err != nil {
		t.Fatal(err)
	}
}

// Whatever the fast path does not know goes to encoding/json, with the same
// result or error.
func TestDecodeIndexFileFallback(t *testing.T) {
	id := strings.Repeat("ab", 32)
	good := `{"packs":[{"id":"` + id + `","blobs":[{"t":1,"id":"` + id + `","o":1,"l":2}]}]}`
	cases := []string{
		good,
		`{"packs":[]}`,
		`{"packs":null}`,
		`{"packs":[],"extra":1}`,
		`{"Packs":[{"ID":"` + id + `","Blobs":[{"T":1,"id":"` + id + `","o":1,"l":2}]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"id":"` + id + `","t":1,"o":1,"l":2}]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"t":1,"id":"` + id + `","o":01,"l":2}]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"t":1,"id":"` + id + `","o":4294967296,"l":2}]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"t":1,"id":"` + id + `","o":1.0,"l":2}]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"t":256,"id":"` + id + `","o":1,"l":2}]}]}`,
		`{"packs":[{"id":"zz","blobs":[]}]}`,
		`{"packs":[{"id":"` + id + `","blobs":[{"t":1,"id":"` + id + `","o":1,"l":2}]}]} x`,
		good[:len(good)-3],
		``,
	}
	for _, c := range cases {
		var want indexFile
		wantErr := json.Unmarshal([]byte(c), &want)
		got, err := decodeIndexFile([]byte(c))
		if (err != nil) != (wantErr != nil) || (err == nil && !reflect.DeepEqual(got, want)) {
			t.Errorf("%q: got %v, %v; json says %v, %v", c, got, err, want, wantErr)
		}
	}
}
