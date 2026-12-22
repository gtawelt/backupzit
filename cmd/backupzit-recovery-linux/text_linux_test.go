//go:build linux

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/sysbackup"
	"github.com/max-zit/backupzit/internal/uilang/uilangtest"
)

// Every text of the program is translated into every language of the
// recovery environment, with the format verbs of the English text.
func TestEveryTextIsTranslated(t *testing.T) {
	uilangtest.CheckCatalog(t, ".", translations, 25)
}

// The summary speaks the language of the medium; an incomplete restore
// says so in it, and its errors are errors there too.
func TestPrintRestoreSummaryTranslated(t *testing.T) {
	old := lang
	t.Cleanup(func() { lang = old })
	res := &sysbackup.RestoreResult{Files: 9, Boot: "UEFI", Errors: []string{"/srv/big.bin: object not found"}}
	for l, want := range map[string][]string{
		"de": {"Wiederherstellung UNVOLLSTÄNDIG: Debian auf /dev/sdb: 9 Dateien", "  Fehler: /srv/big.bin: object not found\n"},
		"fr": {"Restauration INCOMPLÈTE : Debian sur /dev/sdb : 9 fichiers", "  erreur : /srv/big.bin: object not found\n"},
		"ja": {"復元は不完全です：Debian を /dev/sdb へ：9 個のファイル", "  エラー：/srv/big.bin: object not found\n"},
	} {
		lang = l
		var b bytes.Buffer
		printRestoreSummary(&b, "Debian", "/dev/sdb", res)
		for _, w := range want {
			if !strings.Contains(b.String(), w) {
				t.Errorf("%s: %q lacks %q", l, b.String(), w)
			}
		}
	}
}
