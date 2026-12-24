package design

import "testing"

const (
	textMin = 4.5 // WCAG 2.2, 1.4.3
	edgeMin = 3   // 1.4.11: outlines of controls, focus, icons
)

type pair struct {
	what   string
	fg, bg Color
	min    float64
}

// The pairs every interface puts on top of each other. The console and the
// tray have both themes, the recovery program and the PDF report the light
// one; they take these very values, so no interface needs a test of its own.
func pairs(t Theme) []pair {
	ps := []pair{
		{"text on hovered or selected rows", t.Text, t.AccentSoft, textMin},
		{"text on empty partitions (recovery)", t.Text, t.Line2, textMin},
		{"primary button", t.AccentText, t.Accent, textMin},
		{"hovered primary button", t.AccentText, t.AccentHover, textMin},
		{"accent on its soft background", t.Accent, t.AccentSoft, textMin},
		{"sidebar text", t.SideText, t.Side, textMin},
		{"sidebar label", t.SideMuted, t.Side, textMin},
		{"hovered sidebar label", t.SideMuted, t.SideHover, textMin},
		{"icon of the current page", t.SideMuted, t.SideOn, edgeMin},
		{"focus on the sidebar", t.SideFocus, t.Side, edgeMin},
		{"focus on the current page", t.SideFocus, t.SideOn, edgeMin},
		{"ok badge", t.Ok, t.OkBg, textMin},
		{"warning badge", t.Warn, t.WarnBg, textMin},
		{"error badge", t.Bad, t.BadBg, textMin},
		{"info badge", t.Info, t.InfoBg, textMin},
		{"administrator badge", t.RoleAdminFg, t.RoleAdminBg, textMin},
	}
	for _, bg := range []struct {
		name string
		c    Color
	}{{"page", t.Bg}, {"panel", t.Panel}, {"second panel", t.Panel2}} {
		ps = append(ps,
			pair{"text on the " + bg.name, t.Text, bg.c, textMin},
			pair{"muted text on the " + bg.name, t.Muted, bg.c, textMin},
			pair{"link on the " + bg.name, t.Accent, bg.c, textMin},
			pair{"ok on the " + bg.name, t.Ok, bg.c, textMin},
			pair{"warning on the " + bg.name, t.Warn, bg.c, textMin},
			pair{"error on the " + bg.name, t.Bad, bg.c, textMin},
			pair{"info on the " + bg.name, t.Info, bg.c, textMin},
			pair{"outline of a field on the " + bg.name, t.Edge, bg.c, edgeMin},
		)
	}
	return ps
}

func TestContrast(t *testing.T) {
	for name, th := range map[string]Theme{"light": Light, "dark": Dark} {
		for _, p := range pairs(th) {
			if got := Contrast(p.fg, p.bg); got < p.min {
				t.Errorf("%s: %s: %s on %s is %.2f:1, want at least %.1f:1", name, p.what, p.fg, p.bg, got, p.min)
			}
		}
	}
	// White text on these: buttons and partitions of the recovery program,
	// the title of the PDF report.
	white := Light.AccentText
	for what, c := range map[string]Color{
		"header": Light.Side, "destructive button": Light.Bad, "hovered destructive button": Light.BadHover,
		"EFI partition": Light.Info, "reserved partition": Light.Muted, "recovery partition": Light.Warn, "data partition": Light.Ok,
	} {
		if got := Contrast(white, c); got < textMin {
			t.Errorf("recovery: white on the %s %s is %.2f:1, want at least %.1f:1", what, c, got, textMin)
		}
	}
}

func TestContrastFormula(t *testing.T) {
	black, white := Color{}, Color{255, 255, 255}
	if got := Contrast(black, white); got < 20.99 || got > 21.01 {
		t.Errorf("black on white is %.2f:1, want 21:1", got)
	}
	// The usual example of the lightest grey that passes on white.
	if got := Contrast(Color{0x76, 0x76, 0x76}, white); got < 4.5 || got > 4.6 {
		t.Errorf("#767676 on white is %.2f:1, want 4.54:1", got)
	}
}
