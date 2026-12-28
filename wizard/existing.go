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
	ActionUpdate
	ActionGoBack
	ActionUpdateMongo
	ActionTakeOver
)

// Versions compares an installation with the source the wizard deploys.
type Versions struct {
	Checked           bool // false: nothing is known, there are no choices about versions
	Installed, Source Build
	Back              *Recovery // where the installation can go back to, or nil
	Distance          Distance  // from Installed to Source
}

// Same tells that both builds are known and equal.
func (v Versions) Same() bool { return v.Installed.Known() && v.Installed == v.Source }

// Older tells that the source can't read the data of the installation.
func (v Versions) Older() bool { return v.Source.DataFormat() < v.Installed.DataFormat() }

// Downgrade tells that the source lacks commits of the installation and has no others.
func (v Versions) Downgrade() bool {
	return v.Distance.Known && v.Distance.Missing > 0 && v.Distance.Added == 0
}

// Undecided tells that both have a commit, but the source doesn't know the installed one.
func (v Versions) Undecided() bool {
	return !v.Distance.Known && v.Installed.Revision != "" && v.Source.Revision != "" && !v.Same()
}

// Diverged tells that both have commits that the other one lacks.
func (v Versions) Diverged() bool {
	return v.Distance.Known && v.Distance.Missing > 0 && v.Distance.Added > 0
}

// Actions returns the possible choices.
func (i Inspection) Actions() []Action {
	actions := []Action{ActionKeep}
	if i.Locked != "" {
		return actions
	}
	v := i.Versions
	if i.Blocked == "" {
		if i.Adoption != nil {
			if i.Adoption.Conflict == "" && v.Checked && !v.Older() {
				actions = append(actions, ActionTakeOver)
			}
		} else if i.mongoUnfinished() {
			// Everything else would skip the checks of the data.
		} else if i.Options.Restoring && (v.Back != nil || !v.Checked) {
			// Everything else would use the restored database with the present files.
		} else if !v.Checked || !v.Older() {
			if v.Checked && !v.Same() {
				actions = append(actions, ActionUpdate) // repairs too
			} else if len(i.Problems) > 0 {
				actions = append(actions, ActionRestore)
			}
			if i.StateOK {
				actions = append(actions, ActionChange)
			}
		}
		if _, ok := i.CanUpdateMongo(); ok {
			actions = append(actions, ActionUpdateMongo)
		}
		if v.Back != nil {
			actions = append(actions, ActionGoBack)
		}
	}
	return append(actions, ActionClean)
}

// mongoUnfinished tells that an update of MongoDB, or the way back from it, was
// interrupted.
func (i Inspection) mongoUnfinished() bool {
	attempt := i.Options.Attempt
	return i.Options.MongoUpdate != nil || attempt != nil && attempt.GoingBack && attempt.Mongo != ""
}

func AskAction(ctx context.Context, fio FormIO, i Inspection) (Action, error) {
	fio = fio.form()
	labels := map[Action]string{
		ActionKeep:     "Keep it and exit",
		ActionRestore:  "Restore what is missing",
		ActionChange:   "Change the settings",
		ActionClean:    "Create a new clean installation",
		ActionTakeOver: "Take it over, gostfix becomes " + i.Versions.Source.String(),
		ActionUpdate:   "Update gostfix to " + i.Versions.Source.String(),
	}
	description := "Everything except keeping it makes a backup first."
	if from, _ := i.CanUpdateMongo(); i.Options.MongoUpdate != nil {
		labels[ActionUpdateMongo] = "Finish the update of MongoDB"
		description = "The backup of before the update stays."
	} else {
		labels[ActionUpdateMongo] = "Update MongoDB from " + from + " to " + defaultMongoTag
	}
	if i.Options.Restoring && i.Versions.Back != nil {
		description = "Going back was interrupted while you restored the external database. Finish that, then go back again.\n" + description
	}
	if i.Versions.Downgrade() {
		labels[ActionUpdate] = "Replace gostfix by the older " + i.Versions.Source.String()
	} else if i.Versions.Diverged() || i.Versions.Undecided() {
		labels[ActionUpdate] = "Replace gostfix by " + i.Versions.Source.String()
	}
	if back := i.Versions.Back; back != nil {
		labels[ActionGoBack] = "Go back to " + back.Name()
		if back.Build.Known() && back.Build == i.Versions.Installed && back.Mongo == "" {
			labels[ActionGoBack] += ", with the settings before the last change"
		}
	}
	var options []huh.Option[Action]
	for _, action := range i.Actions() {
		options = append(options, huh.NewOption(labels[action], action))
	}
	action := ActionKeep
	err := fio.run(ctx, []section{{
		title:       "Existing installation",
		description: description,
		fields:      []huh.Field{choice(fio, "What should be done?", &action, options...)},
	}})
	return action, err
}

// AskMissing asks what a repair can't restore.
func AskMissing(ctx context.Context, fio FormIO, r Runner, o *Options, m Missing) error {
	if m == (Missing{}) {
		return nil
	}
	fio = fio.form()
	not := func(wanted bool) func() bool { return func() bool { return !wanted } }

	user := userPasswordSection(fio, o)
	user.hidden = not(m.UserPassword)
	certificate := certificateSection(fio, o, func() string { return o.Hostname })
	certificate.hidden = not(m.Certificate)
	certbot := newCertbotAnswers(o, func() string { return o.Hostname })
	sections := []section{certbot.accountSection(fio), certbot.proofSection(fio), certbot.directorySection(fio)}
	for i := range sections {
		hidden := sections[i].hidden
		sections[i].hidden = func() bool { return !m.Certbot || hidden() }
	}
	err := fio.run(ctx, append([]section{
		user,
		{
			title:  "Existing MongoDB server",
			hidden: not(m.MongoPassword),
			fields: []huh.Field{fio.password("Password of "+o.Mongo.User, "", &o.Mongo.Password, ValidateSecretLine)},
		},
		certificate,
	}, sections...))
	if err == nil && m.Certbot {
		certbot.apply()
	}
	return err
}

// CopyImage returns the image that CopyData uses, built tells whether the one of
// gostfix exists.
func CopyImage(imageID string) string {
	if imageID != "" {
		return imageID
	}
	return copyImage
}
