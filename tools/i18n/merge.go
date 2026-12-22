package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
)

// A catalog in the order of its file: git merges the catalogs by lines and
// stops wherever both sides added texts at the same place, although no text
// is in conflict. mergeCatalogs merges them by key instead.
type catalog struct {
	keys []string
	text map[string]string
	// sameLine names, for a text that shares its line with the one before
	// it, that text: such lines stay as they are, so a merge changes only
	// what differs.
	sameLine map[string]string
}

func parseCatalog(b []byte) (catalog, error) {
	c := catalog{text: map[string]string{}, sameLine: map[string]string{}}
	if len(bytes.TrimSpace(b)) == 0 {
		return c, nil // git gives an empty base for a catalog both sides added
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return c, fmt.Errorf("not a JSON object (%v)", err)
	}
	for d.More() {
		end := d.InputOffset()
		k, err := d.Token()
		if err != nil {
			return c, err
		}
		oneLine := !bytes.Contains(b[end:d.InputOffset()], []byte("\n"))
		v, err := d.Token()
		if err != nil {
			return c, err
		}
		key, _ := k.(string)
		text, ok := v.(string)
		if !ok {
			return c, fmt.Errorf("%q: the translation is not a string", key)
		}
		if _, dup := c.text[key]; dup {
			return c, fmt.Errorf("%q is there twice", key)
		}
		if oneLine && len(c.keys) > 0 {
			c.sameLine[key] = c.keys[len(c.keys)-1]
		}
		c.keys = append(c.keys, key)
		c.text[key] = text
	}
	if _, err := d.Token(); err != nil {
		return c, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return c, errors.New("more data after the catalog")
	}
	return c, nil
}

func (c catalog) bytes() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{")
	for i, k := range c.keys {
		if prev, ok := c.sameLine[k]; ok && i > 0 && c.keys[i-1] == prev {
			b.WriteString(" ")
		} else {
			b.WriteString("\n  ")
		}
		for j, s := range []string{k, c.text[k]} {
			var q bytes.Buffer
			enc := json.NewEncoder(&q)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(s); err != nil {
				return nil, err
			}
			b.Write(bytes.TrimSuffix(q.Bytes(), []byte("\n")))
			if j == 0 {
				b.WriteString(": ")
			}
		}
		if i < len(c.keys)-1 {
			b.WriteString(",")
		}
	}
	b.WriteString("\n}\n")
	return b.Bytes(), nil
}

// mergeCatalogs merges two versions of a catalog that both come from base.
// A text only one side changed, added or removed follows that side. Where
// both did something different, the upstream version (theirs) wins, except
// that a text removed there but changed here stays; each such text is
// named in notes for a look at it. The order is that of ours; texts new in
// theirs follow the text they follow there.
func mergeCatalogs(base, ours, theirs []byte) (merged []byte, notes []string, err error) {
	var in [3]catalog
	for i, b := range [][]byte{base, ours, theirs} {
		if in[i], err = parseCatalog(b); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", []string{"base", "ours", "theirs"}[i], err)
		}
	}
	b, o, t := in[0], in[1], in[2]
	out := catalog{text: map[string]string{}, sameLine: o.sameLine}
	for _, k := range o.keys {
		ot := o.text[k]
		bt, inBase := b.text[k]
		tt, inTheirs := t.text[k]
		switch {
		case !inTheirs && inBase && ot == bt:
			continue // removed upstream
		case !inTheirs && inBase:
			notes = append(notes, "removed upstream, changed here "+strconv.Quote(k))
		case inTheirs && ot != tt && (!inBase || tt != bt):
			if !inBase || ot != bt {
				notes = append(notes, "both changed "+strconv.Quote(k))
			}
			ot = tt
		}
		out.keys = append(out.keys, k)
		out.text[k] = ot
	}
	prev := ""
	for i, k := range t.keys {
		if _, ok := out.text[k]; !ok {
			if bt, inBase := b.text[k]; inBase {
				if bt == t.text[k] {
					continue // removed here
				}
				notes = append(notes, "removed here, changed upstream "+strconv.Quote(k))
			}
			at := 0
			if i > 0 {
				at = slices.Index(out.keys, prev) + 1 // 0 when none before it is left
			}
			out.keys = slices.Insert(out.keys, at, k)
			out.text[k] = t.text[k]
		}
		prev = k
	}
	merged, err = out.bytes()
	return merged, notes, err
}

// mergeFiles is "i18n merge BASE OURS THEIRS": it writes the result to
// OURS, as git expects of a merge driver (%O %A %B).
func mergeFiles(base, ours, theirs string) error {
	var in [3][]byte
	for i, f := range []string{base, ours, theirs} {
		b, err := os.ReadFile(f) // #nosec G304 G703 -- path from the command line of a development tool
		if err != nil {
			return err
		}
		in[i] = b
	}
	out, notes, err := mergeCatalogs(in[0], in[1], in[2])
	if err != nil {
		return err
	}
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, "i18n merge:", n)
	}
	return os.WriteFile(ours, out, 0o644) // #nosec G306 G703 -- output file of a development tool, not secret
}
