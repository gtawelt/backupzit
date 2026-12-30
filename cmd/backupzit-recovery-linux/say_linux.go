//go:build linux

package main

import (
	"fmt"
	"io"
	"strings"
	"unicode"
)

// sayTexts are the texts of bz-recovery-start, the start script of the
// Linux recovery medium, by name with the number of their arguments. The
// script prints them with "backupzit-recovery-linux say NAME ARG...", so
// they come in the language of the medium from translations like the
// program's own texts, and the script holds none. The words the
// administrator types (console, shell, reboot, poweroff, exit) stay the
// same in every language, as ERASE does.
var sayTexts = map[string]struct {
	args int
	text func() string
}{
	"header": {1, func() string { return t("BackupZit-Linux-Wiederherstellung - %s", "BackupZit Linux recovery - %s") }},
	"recovery-json": {1, func() string {
		return t("recovery.json auf %s gefunden", "Found recovery.json on %s")
	}},
	"keep-mounted": {3, func() string {
		return t("%s bleibt schreibgeschützt unter %s eingehängt: Dort liegt ein BackupZit-Repository (%s)",
			"Keeping %s mounted read-only at %s: it holds a BackupZit repository (%s)")
	}},
	"start": {0, func() string {
		return t("Offline-Wiederherstellung des Linux-Systems startet. Die Konsole wird nicht gebraucht.",
			"Starting offline Linux system recovery. The console is not required.")
	}},
	"incomplete": {0, func() string {
		return t("*** DIE WIEDERHERSTELLUNG IST UNVOLLSTÄNDIG: Nicht jede Datei ließ sich wiederherstellen\n*** (siehe die Fehler oben). Dem System können Daten fehlen, oder es startet nicht.\n*** Vor dem Neustart prüfen oder erneut wiederherstellen.",
			"*** THE RESTORE IS INCOMPLETE: not every file could be restored (see the\n*** errors above). The restored system may lack data or may not start.\n*** Check it before you reboot, or restore again.")
	}},
	"failed": {1, func() string {
		return t("Die Offline-Wiederherstellung endete mit einem Fehler (Exit-Status %s), siehe oben.",
			"Offline recovery ended with an error (exit status %s), see above.")
	}},
	"journal": {1, func() string {
		return t("Das Wiederherstellungsjournal liegt nur im Arbeitsspeicher und geht beim Neustart oder\nAusschalten verloren: %s\nVorher mit 'shell' auf einen USB-Stick kopieren.",
			"The recovery journal is kept in memory only, it is lost on reboot or\npower-off: %s\nType 'shell' to copy it to a USB stick first.")
	}},
	"ended": {0, func() string {
		return t("Die Offline-Wiederherstellung ist beendet. Enter startet sie erneut, 'console' verbindet\nmit einer BackupZit-Konsole, 'network' setzt eine feste IP-Adresse;\naußerdem gibt es 'shell', 'reboot' und 'poweroff'.",
			"Offline recovery has ended. Press Enter to start it again, type 'console'\nto connect to a BackupZit console, 'network' to set a fixed IP address,\nor 'shell', 'reboot' or 'poweroff'.")
	}},
	"network": {0, func() string { return t("Warten auf das Netzwerk ...", "Waiting for the network...") }},
	"shell":   {0, func() string { return t("Mit 'exit' geht es zurück.", "Type 'exit' to return.") }},
}

// say prints the text name with args and a line break. An unknown name or
// the wrong number of arguments is a mistake in the script: it fails.
func say(w io.Writer, name string, args []string) error {
	s, ok := sayTexts[name]
	if !ok {
		return fmt.Errorf("say: unknown text %q", name)
	}
	if len(args) != s.args {
		return fmt.Errorf("say %s: %d arguments, want %d", name, len(args), s.args)
	}
	a := make([]any, len(args))
	for i, v := range args {
		a[i] = printable(v)
	}
	_, err := fmt.Fprintf(w, s.text()+"\n", a...)
	return err
}

// printable replaces what is not a printable character: the names of folders
// on the disks of the computer are anybody's, and control characters in them
// could change or hide what the screen says. Line breaks and tabs stay, the
// script passes some (the name of the medium).
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}
