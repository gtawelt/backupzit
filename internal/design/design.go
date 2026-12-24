// Package design holds the colors all BackupZit interfaces share: the web
// console, the tray window, the Windows recovery program and the PDF report.
//
// tokens.json is the only place to change one (Design Tokens Format
// 2025.10). go run ./tools/tokens writes the values from there into
// tokens_gen.go, the console's style.css and the tray's ui.html; a test
// fails when that was forgotten.
package design

import (
	"fmt"
	"math"
)

// Color is an sRGB color.
type Color struct{ R, G, B uint8 }

func (c Color) String() string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// Luminance is the relative luminance of WCAG 2.2.
func (c Color) Luminance() float64 {
	linear := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= .04045 {
			return s / 12.92
		}
		return math.Pow((s+.055)/1.055, 2.4)
	}
	return .2126*linear(c.R) + .7152*linear(c.G) + .0722*linear(c.B)
}

// Contrast is the contrast ratio of two colors (1 to 21) of WCAG 2.2.
func Contrast(a, b Color) float64 {
	la, lb := a.Luminance(), b.Luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + .05) / (lb + .05)
}
