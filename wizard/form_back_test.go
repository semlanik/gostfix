package wizard

import (
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// press sends a key through the filter to the form and handles the messages that
// the form sends to itself.
func press(fio FormIO, form *huh.Form, key tea.KeyPressMsg) {
	queue := []tea.Msg{fio.trackBack(nil, key)}
	for len(queue) > 0 {
		msg := queue[0]
		queue = queue[1:]
		_, cmd := form.Update(msg)
		queue = append(queue, formMessages(cmd)...)
	}
}

// formMessages runs cmd and returns the messages of huh, others are for the
// terminal.
func formMessages(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if value := reflect.ValueOf(msg); value.Kind() == reflect.Slice { // batch or sequence
		var messages []tea.Msg
		for i := range value.Len() {
			if next, ok := value.Index(i).Interface().(tea.Cmd); ok {
				messages = append(messages, formMessages(next)...)
			}
		}
		return messages
	}
	if msg != nil && strings.Contains(reflect.TypeOf(msg).PkgPath(), "huh") {
		return []tea.Msg{msg}
	}
	return nil
}

func TestFormGoesBackFromInvalidField(t *testing.T) {
	fio := FormIO{}.form()
	var first, second string
	required := func(s string) error {
		if s == "" {
			return errors.New("required")
		}
		return nil
	}
	agree := false
	form := newForm([]section{
		{title: "Page A", fields: []huh.Field{huh.NewInput().Value(&first)}},
		{title: "Page B", fields: []huh.Field{
			fio.input("Required", "", &second, required),
			huh.NewConfirm().Value(&agree).Validate(check(fio, func(ok bool) error { return required(map[bool]string{true: "y"}[ok]) })),
		}},
		{title: "Page C", fields: []huh.Field{huh.NewInput()}},
	})
	form.Init()
	assertPage := func(want string) {
		t.Helper()
		if view := form.View(); !strings.Contains(view, want) {
			t.Fatalf("%s expected:\n%s", want, view)
		}
	}
	enter, back := tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}

	press(fio, form, enter)
	assertPage("Page B")
	press(fio, form, back)
	assertPage("Page A")

	press(fio, form, enter)
	press(fio, form, enter) // still validated forwards
	assertPage("required")
	press(fio, form, tea.KeyPressMsg{Code: 'x', Text: "x"})
	press(fio, form, enter)
	press(fio, form, enter) // the question isn't answered with yes
	assertPage("Page B")
	press(fio, form, back)
	press(fio, form, back)
	assertPage("Page A")
}

func TestFinishedFormTakesNoInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.WriteString("key"); err != nil {
		t.Fatal(err)
	}
	w.Close()

	old := &formInput{File: r}
	old.done.Store(true)
	if n, err := old.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Errorf("Read = %d, %v", n, err)
	}
	if left, _ := io.ReadAll(&formInput{File: r}); string(left) != "key" {
		t.Errorf("the next form gets %q", left)
	}
}
