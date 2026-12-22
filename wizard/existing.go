package wizard

import (
	"context"

	"charm.land/huh/v2"
)

// Action is what to do with an existing installation.
type Action int

const (
	ActionKeep Action = iota
	ActionRestore
	ActionChange
	ActionClean
)

// Actions returns the possible choices.
func (i Inspection) Actions() []Action {
	actions := []Action{ActionKeep}
	if i.Locked != "" {
		return actions
	}
	if i.Blocked == "" {
		if len(i.Problems) > 0 {
			actions = append(actions, ActionRestore)
		}
		if i.StateOK {
			actions = append(actions, ActionChange)
		}
	}
	return append(actions, ActionClean)
}

func AskAction(ctx context.Context, fio FormIO, i Inspection) (Action, error) {
	fio = fio.form()
	labels := map[Action]string{
		ActionKeep:    "Keep it and exit",
		ActionRestore: "Restore what is missing",
		ActionChange:  "Change the settings",
		ActionClean:   "Create a new clean installation",
	}
	var options []huh.Option[Action]
	for _, action := range i.Actions() {
		options = append(options, huh.NewOption(labels[action], action))
	}
	action := ActionKeep
	err := fio.run(ctx, []section{{
		title:       "Existing installation",
		description: "Everything except keeping it makes a backup first.",
		fields:      []huh.Field{choice(fio, "What should be done?", &action, options...)},
	}})
	return action, err
}

// AskMissing asks what a repair can't restore.
func AskMissing(ctx context.Context, fio FormIO, o *Options, m Missing) error {
	if m == (Missing{}) {
		return nil
	}
	fio = fio.form()
	not := func(wanted bool) func() bool { return func() bool { return !wanted } }

	user := userPasswordSection(fio, o)
	user.hidden = not(m.UserPassword)
	certificate := certificateSection(fio, o, func() string { return o.Hostname })
	certificate.hidden = not(m.Certificate)
	return fio.run(ctx, []section{
		user,
		{
			title:  "Existing MongoDB server",
			hidden: not(m.MongoPassword),
			fields: []huh.Field{fio.password("Password of "+o.Mongo.User, "", &o.Mongo.Password, ValidateSecretLine)},
		},
		certificate,
	})
}

// CopyImage returns the image that CopyData uses, built tells whether the one of
// gostfix exists.
func CopyImage(built bool) string {
	if built {
		return imageTag
	}
	return copyImage
}
