package wizard

import (
	"image/color"
	"math"
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// contrast is the WCAG contrast ratio.
func contrast(a, b color.Color) float64 {
	luminance := func(c color.Color) float64 {
		linear := func(v uint32) float64 {
			s := float64(v) / 0xffff
			if s <= 0.04045 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		r, g, b, _ := c.RGBA()
		return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
	}
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func TestThemeUsesWebColors(t *testing.T) {
	logo, err := os.ReadFile("../web/assets/logo.svg")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logo), webPrimary) {
		t.Errorf("the logo has no %s", webPrimary)
	}
	css, err := os.ReadFile("../web/css/gostfix.css")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"--color-action":   webPrimaryDark,
		"--color-selected": webSecondary,
	} {
		if !strings.Contains(string(css), name+": "+value+";") {
			t.Errorf("%s is not %s in the web interface", name, value)
		}
	}
}

func TestThemeIsGreenAndReadable(t *testing.T) {
	s := theme(false)
	green := map[string]color.Color{
		"group title":   s.Group.Title.GetForeground(),
		"field title":   s.Focused.Title.GetForeground(),
		"blurred title": s.Blurred.Title.GetForeground(),
		"selector":      s.Focused.SelectSelector.GetForeground(),
		"selected":      s.Focused.SelectedOption.GetForeground(),
		"prompt":        s.Focused.TextInput.Prompt.GetForeground(),
		"cursor":        s.Focused.TextInput.Cursor.GetForeground(),
		"help key":      s.Help.ShortKey.GetForeground(),
	}
	for name, c := range green {
		if r, g, b, _ := c.RGBA(); g <= r || g <= b {
			t.Errorf("the %s is not green", name)
		}
	}

	green["description"] = s.Focused.Description.GetForeground()
	green["help"] = s.Help.ShortDesc.GetForeground()
	green["error"] = s.Focused.ErrorMessage.GetForeground()
	for name, c := range green {
		for _, background := range []color.Color{color.Black, color.White} {
			if ratio := contrast(c, background); ratio < 3 {
				t.Errorf("the contrast of the %s on %v is only %.1f", name, background, ratio)
			}
		}
	}
	for name, button := range map[string]lipgloss.Style{"focused": s.Focused.FocusedButton, "blurred": s.Focused.BlurredButton} {
		if ratio := contrast(button.GetForeground(), button.GetBackground()); ratio < 4.5 {
			t.Errorf("the contrast of the %s button is only %.1f", name, ratio)
		}
	}
	for name, style := range map[string]lipgloss.Style{"option": s.Focused.Option, "unselected option": s.Focused.UnselectedOption} {
		if _, ok := style.GetForeground().(lipgloss.NoColor); !ok {
			t.Errorf("the %s doesn't use the text color of the terminal", name)
		}
	}
}
