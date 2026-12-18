package main

import "github.com/max-zit/backupzit/internal/imaging"

// deltaChoiceModes is the order of the delta choice in the wizard's
// options page: index 0 is the default (D-04), the same three modes as
// the command line's --delta auto|on|off.
var deltaChoiceModes = []imaging.DeltaMode{imaging.DeltaAuto, imaging.DeltaOn, imaging.DeltaOff}

// deltaChoiceIndex maps a combo box index to deltaChoiceModes. Anything
// outside the three entries falls back to index 0 (DeltaAuto), never to
// DeltaOff (D-04).
func deltaChoiceIndex(i int) int {
	if i < 0 || i >= len(deltaChoiceModes) {
		return 0
	}
	return i
}

// deltaChoiceMode turns the combo box index into a DeltaMode.
func deltaChoiceMode(i int) imaging.DeltaMode {
	return deltaChoiceModes[deltaChoiceIndex(i)]
}

// deltaChoiceLabel is the label of the delta choice on the options page.
func deltaChoiceLabel() string {
	return t("Nur abweichende Blöcke schreiben:", "Write only blocks that differ:")
}

// deltaChoiceLabels are the three entries of the delta combo box, in the
// order of deltaChoiceModes.
func deltaChoiceLabels() []string {
	return []string{
		t("automatisch (Zieldisk zuerst prüfen)", "automatic (probe the target first)"),
		t("immer (jeden Block vergleichen)", "always (compare every block)"),
		t("aus (alle Blöcke schreiben)", "off (write every block)"),
	}
}

// deltaChoiceSummary is the summary page's line with the chosen delta
// mode; it always ends with CRLF.
func deltaChoiceSummary(i int) string {
	return tf("Nur abweichende Blöcke schreiben: %s\r\n", "Write only blocks that differ: %s\r\n", deltaChoiceLabels()[deltaChoiceIndex(i)])
}
