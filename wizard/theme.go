package wizard

import (
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// Colors of the web interface, see web/css/gostfix.css.
const (
	webPrimary     = "#41cd52"
	webPrimaryDark = "#23873a"
	webSecondary   = "#dcf5e0"
)

// Styles of important lines in plain output, readable on a dark and on a light
// background.
var (
	goodStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#2a9d3a"))
	attentionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c96a00"))
)

// theme gives the forms the green look of the web interface. huh never asks the
// terminal for its background, so every color has to be readable on a dark and
// on a light one: text has a green between those of the web interface, and options
// and answers keep the text color of the terminal.
func theme(bool) *huh.Styles {
	t := huh.ThemeCharm(false)

	green := lipgloss.Color("#2a9d3a")
	gray := lipgloss.Color("243")
	terminal := lipgloss.NoColor{}

	for _, s := range []*huh.FieldStyles{&t.Focused, &t.Blurred} {
		s.Base = s.Base.BorderForeground(lipgloss.Color(webPrimaryDark))
		s.Card = s.Base
		s.Title = s.Title.Foreground(green)
		s.NoteTitle = s.NoteTitle.Foreground(green)
		s.Description = s.Description.Foreground(gray)
		s.SelectSelector = s.SelectSelector.Foreground(green)
		s.Option = s.Option.Foreground(terminal)
		s.UnselectedOption = s.UnselectedOption.Foreground(terminal)
		s.SelectedOption = s.SelectedOption.Foreground(green)
		s.FocusedButton = s.FocusedButton.Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color(webPrimary))
		s.BlurredButton = s.BlurredButton.Foreground(lipgloss.Color("#1f5a29")).Background(lipgloss.Color(webSecondary))
		s.Next = s.FocusedButton
		s.TextInput.Cursor = s.TextInput.Cursor.Foreground(green)
		s.TextInput.Prompt = s.TextInput.Prompt.Foreground(green)
	}

	t.Group.Title = t.Focused.Title
	t.Group.Description = t.Focused.Description
	t.Help.ShortKey = t.Help.ShortKey.Foreground(green)
	t.Help.ShortDesc = t.Help.ShortDesc.Foreground(gray)
	t.Help.ShortSeparator = t.Help.ShortSeparator.Foreground(gray)
	return t
}
