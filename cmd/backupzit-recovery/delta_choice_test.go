package main

import (
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/imaging"
)

func TestDeltaChoiceMode(t *testing.T) {
	for _, c := range []struct {
		index int
		want  imaging.DeltaMode
	}{
		{0, imaging.DeltaAuto},
		{1, imaging.DeltaOn},
		{2, imaging.DeltaOff},
		{-1, imaging.DeltaAuto},
		{3, imaging.DeltaAuto},
		{99, imaging.DeltaAuto},
	} {
		if got := deltaChoiceMode(c.index); got != c.want {
			t.Errorf("deltaChoiceMode(%d) = %q, want %q", c.index, got, c.want)
		}
	}
}

func TestDeltaChoiceLabels(t *testing.T) {
	withLang(t, "de")
	de := deltaChoiceLabels()
	if len(de) != 3 {
		t.Fatalf("de: got %d labels, want 3: %v", len(de), de)
	}
	for i, s := range de {
		if s == "" {
			t.Errorf("de: label %d is empty", i)
		}
	}
	deLabel := deltaChoiceLabel()
	if deLabel == "" {
		t.Error("de: label is empty")
	}

	withLang(t, "en")
	en := deltaChoiceLabels()
	if len(en) != 3 {
		t.Fatalf("en: got %d labels, want 3: %v", len(en), en)
	}
	for i, s := range en {
		if s == "" {
			t.Errorf("en: label %d is empty", i)
		}
		if s == de[i] {
			t.Errorf("en: label %d equals the German text %q", i, s)
		}
	}
	enLabel := deltaChoiceLabel()
	if enLabel == "" {
		t.Error("en: label is empty")
	}
	if enLabel == deLabel {
		t.Errorf("en: label equals the German text %q", enLabel)
	}

	withLang(t, "fr")
	fr := deltaChoiceLabels()
	if len(fr) != 3 {
		t.Fatalf("fr: got %d labels, want 3: %v", len(fr), fr)
	}
	for i, s := range fr {
		if s == "" {
			t.Errorf("fr: label %d is empty", i)
		}
		if s == en[i] {
			t.Errorf("fr: label %d stays English %q", i, s)
		}
	}
	if got := deltaChoiceLabel(); got == "" || got == enLabel {
		t.Errorf("fr: label = %q", got)
	}
}

func TestDeltaChoiceSummary(t *testing.T) {
	withLang(t, "de")
	deLabels := deltaChoiceLabels()
	deSummary := deltaChoiceSummary(0)
	if !strings.HasPrefix(deSummary, "Nur abweichende Blöcke schreiben: ") {
		t.Errorf("de: summary %q", deSummary)
	}
	if !strings.HasSuffix(deSummary, "\r\n") {
		t.Errorf("de: summary does not end with CRLF: %q", deSummary)
	}
	for i, want := range deLabels {
		got := deltaChoiceSummary(i)
		if !strings.Contains(got, want) {
			t.Errorf("de: summary %d %q does not contain %q", i, got, want)
		}
	}
	for _, i := range []int{-1, 3, 99} {
		if got := deltaChoiceSummary(i); got != deSummary {
			t.Errorf("de: summary %d = %q, want the auto text %q", i, got, deSummary)
		}
	}

	withLang(t, "en")
	enLabels := deltaChoiceLabels()
	enSummary := deltaChoiceSummary(0)
	if !strings.HasPrefix(enSummary, "Write only blocks that differ: ") {
		t.Errorf("en: summary %q", enSummary)
	}
	if !strings.HasSuffix(enSummary, "\r\n") {
		t.Errorf("en: summary does not end with CRLF: %q", enSummary)
	}
	for i, want := range enLabels {
		got := deltaChoiceSummary(i)
		if !strings.Contains(got, want) {
			t.Errorf("en: summary %d %q does not contain %q", i, got, want)
		}
	}
	for _, i := range []int{-1, 3, 99} {
		if got := deltaChoiceSummary(i); got != enSummary {
			t.Errorf("en: summary %d = %q, want the auto text %q", i, got, enSummary)
		}
	}
}
