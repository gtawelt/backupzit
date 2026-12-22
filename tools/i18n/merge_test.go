package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func cat(lines ...string) string {
	if len(lines) == 0 {
		return "{\n}\n"
	}
	return "{\n  " + strings.Join(lines, ",\n  ") + "\n}\n"
}

func TestMergeCatalogs(t *testing.T) {
	for _, c := range []struct {
		name               string
		base, ours, theirs []string
		want               []string
		notes              []string
	}{
		{"nothing changed", []string{`"a": "1"`}, []string{`"a": "1"`}, []string{`"a": "1"`}, []string{`"a": "1"`}, nil},
		{"only ours changed", []string{`"a": "1"`}, []string{`"a": "x"`}, []string{`"a": "1"`}, []string{`"a": "x"`}, nil},
		{"only theirs changed", []string{`"a": "1"`}, []string{`"a": "1"`}, []string{`"a": "y"`}, []string{`"a": "y"`}, nil},
		{"both changed alike", []string{`"a": "1"`}, []string{`"a": "z"`}, []string{`"a": "z"`}, []string{`"a": "z"`}, nil},
		{"both changed: theirs, reported", []string{`"a": "1"`}, []string{`"a": "x"`}, []string{`"a": "y"`}, []string{`"a": "y"`}, []string{`both changed "a"`}},
		{"both added differently: theirs, reported", nil, []string{`"a": "x"`}, []string{`"a": "y"`}, []string{`"a": "y"`}, []string{`both changed "a"`}},
		{"removed by theirs", []string{`"a": "1"`, `"b": "2"`}, []string{`"a": "1"`, `"b": "2"`}, []string{`"b": "2"`}, []string{`"b": "2"`}, nil},
		{"removed by theirs, changed by ours: kept", []string{`"a": "1"`}, []string{`"a": "x"`}, nil, []string{`"a": "x"`}, []string{`removed upstream, changed here "a"`}},
		{"removed by ours", []string{`"a": "1"`, `"b": "2"`}, []string{`"b": "2"`}, []string{`"a": "1"`, `"b": "2"`}, []string{`"b": "2"`}, nil},
		{"removed by ours, changed by theirs: theirs", []string{`"a": "1"`, `"b": "2"`}, []string{`"b": "2"`}, []string{`"a": "y"`, `"b": "2"`}, []string{`"a": "y"`, `"b": "2"`}, []string{`removed here, changed upstream "a"`}},
		{"both added at the same place", []string{`"a": "1"`, `"z": "9"`}, []string{`"a": "1"`, `"o": "ours"`, `"z": "9"`}, []string{`"a": "1"`, `"t1": "theirs"`, `"t2": "theirs"`, `"z": "9"`},
			[]string{`"a": "1"`, `"t1": "theirs"`, `"t2": "theirs"`, `"o": "ours"`, `"z": "9"`}, nil},
		{"two texts on a line stay there", []string{`"a": "1", "b": "2"`, `"c": "3"`}, []string{`"a": "1", "b": "2"`, `"c": "x"`}, []string{`"a": "1", "b": "y"`, `"c": "3"`}, []string{`"a": "1", "b": "y"`, `"c": "x"`}, nil},
		{"a text put between them breaks the line", []string{`"a": "1", "b": "2"`}, []string{`"a": "1", "b": "2"`}, []string{`"a": "1"`, `"n": "new"`, `"b": "2"`}, []string{`"a": "1"`, `"n": "new"`, `"b": "2"`}, nil},
		{"order of ours stays", []string{`"b": "2"`, `"a": "1"`}, []string{`"b": "2"`, `"a": "1"`}, []string{`"a": "1"`, `"b": "2"`, `"c": "3"`}, []string{`"b": "2"`, `"c": "3"`, `"a": "1"`}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, notes, err := mergeCatalogs([]byte(cat(c.base...)), []byte(cat(c.ours...)), []byte(cat(c.theirs...)))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != cat(c.want...) {
				t.Errorf("got\n%swant\n%s", got, cat(c.want...))
			}
			if !slices.Equal(notes, c.notes) {
				t.Errorf("notes %q, want %q", notes, c.notes)
			}
		})
	}
}

func TestMergeCatalogsRefusesBrokenInput(t *testing.T) {
	ok := []byte(cat(`"a": "1"`))
	for name, bad := range map[string]string{
		"conflict markers": "{\n<<<<<<< ours\n  \"a\": \"1\"\n}\n",
		"no strings":       `{"a": 1}`,
		"key twice":        `{"a": "1", "a": "2"}`,
		"array":            `["a"]`,
		"more after it":    `{"a": "1"} {"b": "2"}`,
	} {
		if _, _, err := mergeCatalogs(ok, []byte(bad), ok); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// Merging a catalog with itself writes the same bytes: a merge changes
// only the lines that differ.
func TestMergeKeepsTheCatalogsBytes(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "internal", "server", "i18n", "*.json"))
	if len(files) < 15 {
		t.Fatalf("found %d catalogs", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		got, notes, err := mergeCatalogs(b, b, b)
		if err != nil || len(notes) > 0 {
			t.Fatalf("%s: %v %v", f, err, notes)
		}
		if string(got) != string(b) {
			t.Errorf("%s changes when written back", filepath.Base(f))
		}
	}
}
